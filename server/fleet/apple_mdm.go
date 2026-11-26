package fleet

import (
	"bytes"
	"context"
	"crypto/md5" // nolint: gosec
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/server/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/godep"
)

const ADUEEnrollmentChallengeExpiration = 1 * time.Hour

// DefaultAutomaticEnrollmentTokenGracePeriodHours and
// MaxAutomaticEnrollmentTokenGracePeriodHours bound how long the previous
// automatic enrollment token keeps working after a rotation.
const (
	DefaultAutomaticEnrollmentTokenGracePeriodHours = 24
	MaxAutomaticEnrollmentTokenGracePeriodHours     = 720
)

// MDMAppleDEPEnrollmentChallengeExpiration is how long the one-time token
// handed out after end user authentication during automatic enrollment (ADE)
// stays valid.
const MDMAppleDEPEnrollmentChallengeExpiration = 1 * time.Hour

// Sentinel errors for recovery lock rotation
var (
	// ErrRecoveryLockRotationPending indicates a rotation is already in progress for the host.
	ErrRecoveryLockRotationPending = errors.New("recovery lock rotation already pending")

	// ErrRecoveryLockNotEligible indicates the host is not eligible for rotation
	// (e.g., wrong status, operation type, or no existing password).
	ErrRecoveryLockNotEligible = errors.New("host not eligible for recovery lock rotation")
)

// Sentinel errors for managed local account password rotation.
var (
	// ErrManagedLocalAccountRotationPending indicates a rotation is already in progress for the host.
	ErrManagedLocalAccountRotationPending = errors.New("managed local account rotation already pending")

	// ErrManagedLocalAccountNotEligible indicates the host is not eligible for rotation
	// (e.g., no existing password, status=failed, missing account UUID).
	ErrManagedLocalAccountNotEligible = errors.New("host not eligible for managed local account rotation")
)

type MDMAppleCommandIssuer interface {
	InstallProfile(ctx context.Context, hostUUIDs []string, profile mobileconfig.Mobileconfig, uuid string, name string) error
	RemoveProfile(ctx context.Context, hostUUIDs []string, identifier string, uuid string, name string) error
	DeviceLock(ctx context.Context, host *Host, uuid string) (unlockPIN string, err error)
	EnableLostMode(ctx context.Context, host *Host, commandUUID string, orgName string) error
	DisableLostMode(ctx context.Context, host *Host, commandUUID string) error
	EraseDevice(ctx context.Context, host *Host, uuid string) error
	InstallEnterpriseApplication(ctx context.Context, hostUUIDs []string, uuid string, manifestURL string) error
	DeviceConfigured(ctx context.Context, hostUUID, cmdUUID string) error
	SetRecoveryLock(ctx context.Context, hostUUIDs []string, cmdUUID string) error
	RotateRecoveryLock(ctx context.Context, hostUUIDs []string, cmdUUID string) error
	SetAutoAdminPassword(ctx context.Context, hostUUID, guid string, passwordHashPlist []byte, cmdUUID string) error
	ClearPasscode(ctx context.Context, hostUUID []string, cmdUUID string) error
	RotateFileVaultKey(ctx context.Context, hostUUID, cmdUUID string, replyCertDER []byte) error
}

// MDMAppleEnrollmentType is the type for Apple MDM enrollments.
type MDMAppleEnrollmentType string

const (
	// MDMAppleEnrollmentTypeAutomatic is the value for automatic enrollments.
	MDMAppleEnrollmentTypeAutomatic MDMAppleEnrollmentType = "automatic"
	// MDMAppleEnrollmentTypeManual is the value for manual enrollments.
	MDMAppleEnrollmentTypeManual MDMAppleEnrollmentType = "manual"
)

// Well-known status responses
const (
	MDMAppleStatusAcknowledged       = "Acknowledged"
	MDMAppleStatusError              = "Error"
	MDMAppleStatusCommandFormatError = "CommandFormatError"
	MDMAppleStatusIdle               = "Idle"
	MDMAppleStatusNotNow             = "NotNow"
)

// Statuses a device will not answer again; NotNow is still outstanding and gets re-served.
var MDMAppleTerminalStatuses = []string{MDMAppleStatusAcknowledged, MDMAppleStatusError, MDMAppleStatusCommandFormatError}

// MDMAppleEnrollmentProfilePayload contains the data necessary to create
// an enrollment profile in Fleet.
type MDMAppleEnrollmentProfilePayload struct {
	// Type is the type of the enrollment.
	Type MDMAppleEnrollmentType `json:"type"`
	// DEPProfile is the JSON object with the following Apple-defined fields:
	// https://developer.apple.com/documentation/devicemanagement/profile
	//
	// DEPProfile is nil when Type is MDMAppleEnrollmentTypeManual.
	DEPProfile *json.RawMessage `json:"dep_profile"`
	// Token should be auto-generated.
	Token string `json:"-"`
}

// MDMAppleEnrollmentProfile represents an Apple MDM enrollment profile in Fleet.
// Such enrollment profiles are used to enroll Apple devices to Fleet.
type MDMAppleEnrollmentProfile struct {
	// ID is the unique identifier of the enrollment in Fleet.
	ID uint `json:"id" db:"id"`
	// Token is a random identifier for an enrollment. Currently as the authentication
	// token to protect access to the enrollment.
	Token string `json:"token" db:"token"`
	// Type is the type of the enrollment.
	Type MDMAppleEnrollmentType `json:"type" db:"type"`
	// DEPProfile is the JSON object with the following Apple-defined fields:
	// https://developer.apple.com/documentation/devicemanagement/profile
	//
	// DEPProfile is nil when Type is MDMAppleEnrollmentTypeManual.
	DEPProfile *json.RawMessage `json:"dep_profile" db:"dep_profile"`
	// EnrollmentURL is the URL where an enrollment is served.
	EnrollmentURL string `json:"enrollment_url" db:"-"`

	UpdateCreateTimestamps
}

// AuthzType implements authz.AuthzTyper.
func (m MDMAppleEnrollmentProfile) AuthzType() string {
	return "mdm_apple_enrollment_profile"
}

// MDMAppleManualEnrollmentProfile is used for authorization checks to get the standard Fleet manual
// enrollment profile. The actual data is returned as raw bytes.
type MDMAppleManualEnrollmentProfile struct{}

// AuthzType implements authz.AuthzTyper
func (m MDMAppleManualEnrollmentProfile) AuthzType() string {
	return "mdm_apple_manual_enrollment_profile"
}

// MDMAppleDEPKeyPair contains the DEP public key certificate and private key pair. Both are PEM encoded.
type MDMAppleDEPKeyPair struct {
	PublicKey  []byte `json:"public_key"`
	PrivateKey []byte `json:"private_key"`
}

// MDMAppleInstaller holds installer packages for Apple devices.
type MDMAppleInstaller struct {
	// ID is the unique identifier of the installer in Fleet.
	ID uint `json:"id" db:"id"`
	// Name is the name of the installer (usually the package file name).
	Name string `json:"name" db:"name"`
	// Size is the size of the installer package.
	Size int64 `json:"size" db:"size"`
	// Manifest is the manifest of the installer. Generated from the installer
	// contents and ready to use in `InstallEnterpriseApplication` commands.
	Manifest string `json:"manifest" db:"manifest"`
	// Installer is the actual installer contents.
	Installer []byte `json:"-" db:"installer"`
	// URLToken is a random token used for authentication to protect access to installers.
	// Applications deployede via InstallEnterpriseApplication must be publicly accessible,
	// this hard to guess token provides some protection.
	URLToken string `json:"url_token" db:"url_token"`
	// URL is the full URL where the installer is served.
	URL string `json:"url"`
}

// AuthzType implements authz.AuthzTyper.
func (m MDMAppleInstaller) AuthzType() string {
	return "mdm_apple_installer"
}

// MDMAppleDevice represents an MDM enrolled Apple device.
type MDMAppleDevice struct {
	// ID is the device hardware UUID.
	ID string `json:"id" db:"id"`
	// SerialNumber is the serial number of the Apple device.
	SerialNumber string `json:"serial_number" db:"serial_number"`
	// Enabled indicates whether the device is currently enrolled.
	// It's set to false when a device unenrolls from Fleet.
	Enabled bool `json:"enabled" db:"enabled"`
}

// AuthzType implements authz.AuthzTyper.
func (m MDMAppleDevice) AuthzType() string {
	return "mdm_apple_device"
}

// MDMAppleDEPDevice represents an Apple device in Apple Business (AB).
type MDMAppleDEPDevice struct {
	godep.Device
}

// AuthzType implements authz.AuthzTyper.
func (m MDMAppleDEPDevice) AuthzType() string {
	return "mdm_apple_dep_device"
}

// These following types are copied from nanomdm.

// EnrolledAPIResult is a per-enrollment API result.
type EnrolledAPIResult struct {
	PushError    string `json:"push_error,omitempty"`
	PushResult   string `json:"push_result,omitempty"`
	CommandError string `json:"command_error,omitempty"`
}

// EnrolledAPIResults is a map of enrollments to a per-enrollment API result.
type EnrolledAPIResults map[string]*EnrolledAPIResult

type MDMAppleCommandTimeoutError struct{}

func (e MDMAppleCommandTimeoutError) Error() string {
	return "Timeout waiting for MDM device to acknowledge command"
}

func (e MDMAppleCommandTimeoutError) StatusCode() int {
	return http.StatusGatewayTimeout
}

type PayloadScope string

const (
	PayloadScopeUser   PayloadScope = "User"
	PayloadScopeSystem PayloadScope = "System"
)

// MDMAppleConfigProfile represents an Apple MDM configuration profile in Fleet.
// Configuration profiles are used to configure Apple devices .
// See also https://developer.apple.com/documentation/devicemanagement/configuring_multiple_devices_using_profiles.
type MDMAppleConfigProfile struct {
	// ProfileUUID is the unique identifier of the configuration profile in
	// Fleet. For Apple profiles, it is the letter "a" followed by a uuid.
	ProfileUUID string `db:"profile_uuid" json:"profile_uuid"`
	// Deprecated: ProfileID is the old unique id of the configuration profile in
	// Fleet. It is still maintained and generated for new profiles, but only
	// used in legacy API endpoints.
	ProfileID uint `db:"profile_id" json:"profile_id"`
	// TeamID is the id of the team with which the configuration is associated. A nil team id
	// represents a configuration profile that is not associated with any team.
	TeamID *uint `db:"team_id" json:"team_id" renameto:"fleet_id"`
	// Identifier corresponds to the payload identifier of the associated mobileconfig payload.
	// Fleet requires that Identifier must be unique in combination with the Name and TeamID.
	Identifier string `db:"identifier" json:"identifier"`
	// Scope is the PayloadScope attribute of the profile. It is used to determine how the profile
	// is applied. Valid values are "User" and "System". System profiles are applied to the
	// device channel whereas User scoped profiles are applied to the user channel if it exists for
	// a given host, otherwise the device channel.
	Scope PayloadScope `db:"scope" json:"scope"`
	// Name corresponds to the payload display name of the associated mobileconfig payload.
	// Fleet requires that Name must be unique in combination with the Identifier and TeamID.
	Name string `db:"name" json:"name"`
	// Description is free text written by the admin. It is not part of the
	// checksum, so changing it never re-delivers the profile.
	Description string `db:"description" json:"description"`
	// Mobileconfig is the byte slice corresponding to the XML property list (i.e. plist)
	// representation of the configuration profile. It must be XML or PKCS7 parseable.
	Mobileconfig mobileconfig.Mobileconfig `db:"mobileconfig" json:"-"`
	// Checksum is an MD5 hash of the Mobileconfig bytes
	Checksum         []byte                      `db:"checksum" json:"checksum,omitempty"`
	LabelsIncludeAll []ConfigurationProfileLabel `db:"-" json:"labels_include_all,omitempty"`
	LabelsIncludeAny []ConfigurationProfileLabel `db:"-" json:"labels_include_any,omitempty"`
	LabelsExcludeAny []ConfigurationProfileLabel `db:"-" json:"labels_exclude_any,omitempty"`
	CreatedAt        time.Time                   `db:"created_at" json:"created_at"`
	UploadedAt       time.Time                   `db:"uploaded_at" json:"updated_at"` // NOTE: JSON field is still `updated_at` for historical reasons, would be an API breaking change
	SecretsUpdatedAt *time.Time                  `db:"secrets_updated_at" json:"-"`

	// SelfService indicates the profile is a self-service profile, meaning it can be managed by the end user or the IT admin,
	// but will not be automatically installed unless opted in to.
	SelfService bool `db:"self_service" json:"self_service"`
	// Hidden can be used as an indicator in UI's to hide certain profiles from being displayed.
	Hidden bool `db:"hidden" json:"hidden"`
}

// MDMProfilesUpdates flags updates that were done during batch processing of profiles.
type MDMProfilesUpdates struct {
	AppleConfigProfile   bool
	WindowsConfigProfile bool
	AppleDeclaration     bool
	AndroidConfigProfile bool
}

// ConfigurationProfileLabel represents the many-to-many relationship between
// profiles and labels.
//
// NOTE: json representation of the fields is a bit awkward to match the
// required API response, as this struct is returned within profile
// responses.
//
// NOTE The fields in this struct other than LabelName and LabelID
// MAY NOT BE SET CORRECTLY, dependong on where they're being ingested from.
type ConfigurationProfileLabel struct {
	ProfileUUID string `db:"profile_uuid" json:"-"`
	LabelName   string `db:"label_name" json:"name"`
	LabelID     uint   `db:"label_id" json:"id,omitempty"`   // omitted if 0 (which is impossible if the label is not broken)
	Broken      bool   `db:"broken" json:"broken,omitempty"` // omitted (not rendered to JSON) if false
	Exclude     bool   `db:"exclude" json:"-"`               // not rendered in JSON, used to store the profile in LabelsIncludeAll, LabelsIncludeAny, or LabelsExcludeAny on the parent profile
	RequireAll  bool   `db:"require_all" json:"-"`           // not rendered in JSON, used to store the profile in  LabelsIncludeAll, LabelsIncludeAny, or LabelsIncludeAny on the parent profile
}

func NewMDMAppleConfigProfile(raw []byte, teamID *uint) (*MDMAppleConfigProfile, error) {
	mc := mobileconfig.Mobileconfig(raw)
	cp, err := mc.ParseConfigProfile()
	if err != nil {
		return nil, fmt.Errorf("new MDMAppleConfigProfile: %w", err)
	}
	return &MDMAppleConfigProfile{
		TeamID:       teamID,
		Identifier:   cp.PayloadIdentifier,
		Name:         cp.PayloadDisplayName,
		Mobileconfig: mc,
		Scope:        PayloadScope(cp.PayloadScope),
	}, nil
}

// PayloadDisplayNameFromMobileconfig returns the top-level PayloadDisplayName
// of a raw .mobileconfig, or "" when it can't be parsed (for example a stored
// profile whose <data> still holds an unexpanded secret). A regex won't do:
// nested payloads carry their own PayloadDisplayName and often come first.
func PayloadDisplayNameFromMobileconfig(raw []byte) string {
	parsed, err := mobileconfig.Mobileconfig(raw).ParseConfigProfile()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(parsed.PayloadDisplayName)
}

// ValidateNoSecretsInProfileName checks if any PayloadDisplayName in the raw XML content of a profile,
// at any depth, contains FLEET_SECRET_ variables.
func ValidateNoSecretsInProfileName(xmlContent []byte) error {
	return validateNoSecretsInProfileKey(xmlContent, "PayloadDisplayName", false)
}

// ValidateNoSecretsInProfileIdentifier checks if the top-level PayloadIdentifier in the raw XML content of
// a profile contains FLEET_SECRET_ variables. Nested payload identifiers aren't stored, so they may use them.
func ValidateNoSecretsInProfileIdentifier(xmlContent []byte) error {
	return validateNoSecretsInProfileKey(xmlContent, "PayloadIdentifier", true)
}

// ValidateNoSecretsInDeclarationIdentifier checks if the Identifier of a raw declaration or activation contains
// FLEET_SECRET_ variables. The stored identifier is read from it after its secrets are expanded.
func ValidateNoSecretsInDeclarationIdentifier(rawJSON []byte) error {
	var decl struct{ Identifier string }
	if err := json.Unmarshal([]byte(secretsOutsideJSONStringsAsZero(string(rawJSON))), &decl); err != nil {
		// Not valid JSON: left to the parse of the expanded declaration to reject.
		return nil
	}
	if len(ContainsPrefixVars(decl.Identifier, ServerSecretPrefix)) > 0 {
		return errors.New("Identifier cannot contain FLEET_SECRET variables")
	}
	return nil
}

// secretsOutsideJSONStringsAsZero replaces FLEET_SECRET_ variables outside JSON strings with 0, so a declaration that
// uses one as a number or boolean can be read before its secrets are expanded.
func secretsOutsideJSONStringsAsZero(rawJSON string) string {
	inString := make([]bool, len(rawJSON))
	var in, escaped bool
	for i := 0; i < len(rawJSON); i++ {
		inString[i] = in
		switch {
		case escaped:
			escaped = false
		case in && rawJSON[i] == '\\':
			escaped = true
		case rawJSON[i] == '"':
			in = !in
		}
	}
	return MaybeExpand(rawJSON, func(name string, start, _ int) (string, bool) {
		if inString[start] || !strings.HasPrefix(name, ServerSecretPrefix) {
			return "", false
		}
		return "0", true
	})
}

// validateNoSecretsInProfileKey reads keys and values the way the plist parser reads them, which drops
// comments and decodes CDATA and character references, because the stored name and identifier are parsed
// from the profile after its secrets are expanded.
func validateNoSecretsInProfileKey(xmlContent []byte, key string, topLevelOnly bool) error {
	dec := xml.NewDecoder(bytes.NewReader(xmlContent))
	// The parser takes the first dictionary as the profile, with or without a <plist> around it.
	var depth, topLevelDepth int
	var valueNext bool
	for {
		tok, err := dec.Token()
		if err != nil {
			// Not valid XML: left to the parse of the expanded profile to reject.
			return nil
		}
		switch el := tok.(type) {
		case xml.EndElement:
			depth--
		case xml.StartElement:
			switch {
			case el.Name.Local == "key":
				var k string
				if err := dec.DecodeElement(&k, &el); err != nil {
					return nil
				}
				valueNext = k == key && (!topLevelOnly || depth == topLevelDepth)
			case valueNext:
				valueNext = false
				var value string
				if err := dec.DecodeElement(&value, &el); err != nil {
					return nil
				}
				if len(ContainsPrefixVars(value, ServerSecretPrefix)) > 0 {
					return fmt.Errorf("%s cannot contain FLEET_SECRET variables", key)
				}
			default:
				depth++
				if el.Name.Local == "dict" && topLevelDepth == 0 {
					topLevelDepth = depth
				}
			}
		}
	}
}

func (cp MDMAppleConfigProfile) ValidateUserProvided(allowCustomFileVault bool) error {
	// first screen the top-level object for reserved identifiers and names
	if _, ok := mobileconfig.FleetPayloadIdentifiers()[cp.Identifier]; ok {
		return fmt.Errorf("payload identifier %s is not allowed", cp.Identifier)
	}
	fleetNames := mdm.FleetReservedProfileNames()
	if _, ok := fleetNames[cp.Name]; ok {
		return fmt.Errorf("payload display name %s is not allowed", cp.Name)
	}

	// then screen the payload content for reserved identifiers, names, and types
	return cp.Mobileconfig.ScreenPayloads(allowCustomFileVault)
}

// HostMDMAppleProfile represents the status of an Apple MDM profile in a host.
type HostMDMAppleProfile struct {
	HostUUID            string             `db:"host_uuid" json:"-"`
	CommandUUID         string             `db:"command_uuid" json:"-"`
	ProfileUUID         string             `db:"profile_uuid" json:"profile_uuid"`
	Name                string             `db:"name" json:"name"`
	Identifier          string             `db:"identifier" json:"-"`
	Status              *MDMDeliveryStatus `db:"status" json:"status"`
	OperationType       MDMOperationType   `db:"operation_type" json:"operation_type"`
	Detail              string             `db:"detail" json:"detail"`
	VariablesUpdatedAt  *time.Time         `db:"variables_updated_at" json:"-"`
	Scope               PayloadScope       `db:"scope" json:"scope"`
	ManagedLocalAccount string             `db:"managed_local_account" json:"managed_local_account"`
	SelfService         bool               `db:"self_service" json:"self_service"`
	Hidden              bool               `db:"hidden" json:"hidden"`
}

// ToHostMDMProfile converts the HostMDMAppleProfile to a HostMDMProfile.
func (p HostMDMAppleProfile) ToHostMDMProfile(platform string) HostMDMProfile {
	scope := "device"
	if p.Scope == PayloadScopeUser {
		scope = "user"
	}
	return HostMDMProfile{
		HostUUID:            p.HostUUID,
		ProfileUUID:         p.ProfileUUID,
		Name:                p.Name,
		Identifier:          p.Identifier,
		Status:              p.Status.StringPtr(),
		OperationType:       p.OperationType,
		Detail:              p.Detail,
		Platform:            platform,
		Scope:               &scope,
		ManagedLocalAccount: &p.ManagedLocalAccount,
		SelfService:         p.SelfService,
		Hidden:              p.Hidden,
	}
}

// HostMDMCertificateProfile represents the status of an MDM certificate profile (SCEP payload) along with the
// associated certificate metadata.
type HostMDMCertificateProfile struct {
	HostUUID             string             `db:"host_uuid"`
	ProfileUUID          string             `db:"profile_uuid"`
	Status               *MDMDeliveryStatus `db:"status"`
	ChallengeRetrievedAt *time.Time         `db:"challenge_retrieved_at"`
	NotValidBefore       *time.Time         `db:"not_valid_before"`
	NotValidAfter        *time.Time         `db:"not_valid_after"`
	Type                 CAConfigAssetType  `db:"type"`
	CAName               string             `db:"ca_name"`
	Serial               *string            `db:"serial"`
}

type HostMDMProfileDetail string

const (
	HostMDMProfileDetailFailedWasVerified  HostMDMProfileDetail = "Failed, was verified"
	HostMDMProfileDetailFailedWasVerifying HostMDMProfileDetail = "Failed, was verifying"
)

// Message returns a human-friendly message for the detail.
func (d HostMDMProfileDetail) Message() string {
	switch d {
	case HostMDMProfileDetailFailedWasVerified:
		return "This setting had been verified by osquery, but has since been found missing on the host."
	case HostMDMProfileDetailFailedWasVerifying:
		return "The MDM protocol returned a success but the setting couldn’t be verified by osquery."
	default:
		return string(d)
	}
}

type MDMAppleProfilePayload struct {
	ProfileUUID        string             `db:"profile_uuid"`
	ProfileIdentifier  string             `db:"profile_identifier"`
	ProfileName        string             `db:"profile_name"`
	HostUUID           string             `db:"host_uuid"`
	HostPlatform       string             `db:"host_platform"`
	Checksum           []byte             `db:"checksum"`
	SecretsUpdatedAt   *time.Time         `db:"secrets_updated_at"`
	Status             *MDMDeliveryStatus `db:"status" json:"status"`
	OperationType      MDMOperationType   `db:"operation_type"`
	Detail             string             `db:"detail"`
	CommandUUID        string             `db:"command_uuid"`
	IgnoreError        bool               `db:"ignore_error"`
	Scope              PayloadScope       `db:"scope"`
	DeviceEnrolledAt   *time.Time         `db:"device_enrolled_at"`
	VariablesUpdatedAt *time.Time         `db:"variables_updated_at"`
	// CancelOnly marks a removal carried through the reconciler solely so its
	// already-queued RemoveProfile command can be cancelled, because the same
	// identifier is being installed again on the host under a different profile
	// UUID. Delivering the removal would strip the profile the admin just asked
	// for, so nothing is ever enqueued for these rows.
	CancelOnly bool `db:"-"`
	// AdoptedByProfileUUID marks a row whose state an identical same-identifier
	// profile took over (a fleet transfer). Deleting the row moves its managed
	// certificate tracking to that profile, since the certificate stays on the
	// device.
	AdoptedByProfileUUID string `db:"-"`
}

// DidNotInstallOnHost indicates whether this profile was not installed on the host (and
// therefore is not, as far as Fleet knows, currently on the host).
// The profile in Pending status could be on the host, but Fleet has not received an Acknowledged status yet.
func (p *MDMAppleProfilePayload) DidNotInstallOnHost() bool {
	return p.Status != nil && (*p.Status == MDMDeliveryFailed || *p.Status == MDMDeliveryPending) && p.OperationType == MDMOperationTypeInstall
}

// FailedInstallOnHost indicates whether this profile failed to install on the host.
func (p *MDMAppleProfilePayload) FailedInstallOnHost() bool {
	return p.Status != nil && *p.Status == MDMDeliveryFailed && p.OperationType == MDMOperationTypeInstall
}

func (p *MDMAppleProfilePayload) FailedVerificationOnHost() bool {
	return p.FailedInstallOnHost() &&
		(p.Detail == string(HostMDMProfileDetailFailedWasVerifying) ||
			p.Detail == string(HostMDMProfileDetailFailedWasVerified))
}

// PendingInstallOnHost indicates whether this profile is pending to install on the host.
// The profile in Pending status could be on the host, but Fleet has not received an Acknowledged status yet.
func (p *MDMAppleProfilePayload) PendingInstallOnHost() bool {
	return p.Status != nil && *p.Status == MDMDeliveryPending && p.OperationType == MDMOperationTypeInstall
}

type MDMAppleBulkUpsertHostProfilePayload struct {
	ProfileUUID        string
	ProfileIdentifier  string
	ProfileName        string
	HostUUID           string
	CommandUUID        string
	OperationType      MDMOperationType
	Status             *MDMDeliveryStatus
	Detail             string
	Checksum           []byte
	SecretsUpdatedAt   *time.Time
	IgnoreError        bool
	VariablesUpdatedAt *time.Time
	Scope              PayloadScope
}

// AppleHostReconcileInfo is a per-host record used by the batched Apple
// profile reconciler. It contains only the fields needed to decide which
// profiles should be installed on the host given its team, platform, and
// label membership.
type AppleHostReconcileInfo struct {
	HostID           uint       `db:"id"`
	UUID             string     `db:"uuid"`
	TeamID           *uint      `db:"team_id"`
	Platform         string     `db:"platform"`
	LabelUpdatedAt   time.Time  `db:"label_updated_at"`
	DeviceEnrolledAt *time.Time `db:"device_enrolled_at"`
}

// EffectiveTeamID returns 0 for hosts not in a team. team_id=0 is its own
// team (the "no team" / global scope), NOT a fallback for teamed hosts:
// a host with team_id=5 matches profiles with team_id=5 only, it does
// not also inherit team_id=0 profiles. Equality between EffectiveTeamID
// and a profile's team_id is the correct match check.
func (h *AppleHostReconcileInfo) EffectiveTeamID() uint {
	if h.TeamID == nil {
		return 0
	}
	return *h.TeamID
}

// AppleProfileIncludeMode aliases the platform-neutral include mode; see
// MDMProfileIncludeMode in mdm_reconcile.go.
type AppleProfileIncludeMode = MDMProfileIncludeMode

const (
	AppleProfileIncludeNone = MDMProfileIncludeNone
	AppleProfileIncludeAll  = MDMProfileIncludeAll
	AppleProfileIncludeAny  = MDMProfileIncludeAny
)

// AppleProfileLabelRef aliases the platform-neutral label reference; see
// MDMProfileLabelRef in mdm_reconcile.go.
type AppleProfileLabelRef = MDMProfileLabelRef

// AppleLabeledEntity aliases the platform-neutral label-gated entity view;
// see MDMLabeledEntity in mdm_reconcile.go. Both AppleProfileForReconcile
// and AppleDeclarationForReconcile implement it so the same dispatcher and
// handlers run against both Apple reconcilers as well as other platforms'
// reconcilers.
type AppleLabeledEntity = MDMLabeledEntity

// AppleProfileForReconcile is the profile data needed by the batched
// reconciler to compute desired state per host in memory.
//
// Include and exclude labels are stored separately so a profile can carry
// both: applicability becomes (include gate passes) AND (exclude gate
// passes), with each gate skipped when its slice is empty.
type AppleProfileForReconcile struct {
	ProfileUUID       string
	ProfileIdentifier string
	ProfileName       string
	TeamID            uint // 0 means global
	Checksum          []byte
	SecretsUpdatedAt  *time.Time
	Scope             PayloadScope
	IncludeMode       AppleProfileIncludeMode
	IncludeLabels     []AppleProfileLabelRef
	ExcludeLabels     []AppleProfileLabelRef
	SelfService       bool
	Hidden            bool
}

// AppleLabeledEntity implementation.
func (p *AppleProfileForReconcile) GetTeamID() uint { return p.TeamID }

func (p *AppleProfileForReconcile) GetIncludeMode() AppleProfileIncludeMode { return p.IncludeMode }

func (p *AppleProfileForReconcile) GetIncludeLabels() []AppleProfileLabelRef { return p.IncludeLabels }

func (p *AppleProfileForReconcile) GetExcludeLabels() []AppleProfileLabelRef { return p.ExcludeLabels }

// HasBrokenLabel reports whether any include or exclude label on the
// profile references a deleted label. Used to keep broken-label profiles
// exempt from removal (matches legacy behaviour: a profile with a broken
// label is never auto-removed from a host that already has it).
func (p *AppleProfileForReconcile) HasBrokenLabel() bool {
	return anyMDMLabelBroken(p.IncludeLabels) || anyMDMLabelBroken(p.ExcludeLabels)
}

// AppleDeclarationForReconcile is the declaration data needed by the
// batched DDM reconciler. The label-gating fields mirror
// AppleProfileForReconcile exactly so the same dispatcher and handlers
// run against both — there is no second copy of the team / platform /
// label logic to fall out of sync.
type AppleDeclarationForReconcile struct {
	DeclarationUUID       string
	DeclarationIdentifier string
	DeclarationName       string
	TeamID                uint // 0 means global
	Token                 []byte
	SecretsUpdatedAt      *time.Time
	Scope                 PayloadScope
	IncludeMode           AppleProfileIncludeMode
	IncludeLabels         []AppleProfileLabelRef
	ExcludeLabels         []AppleProfileLabelRef
	// HasFleetVariables is true if the declaration references any per-host Fleet
	// variable that is expanded at delivery time: a $FLEET_VAR_* or a custom host
	// vital ($FLEET_HOST_VITAL_*). Both behave identically here — the reconciler
	// sets VariablesUpdatedAt on the host declaration row so the host knows to
	// re-deliver when a variable value changes — so they share this flag even
	// though custom host vitals are a separate variable namespace.
	//
	// This does not cover $FLEET_SECRET_* variables and SecretsUpdatedAt as that is handled at upload time
	// where we extract the secrets and their last update time.
	HasFleetVariables bool

	// AssetsUpdatedAt is the most recent uploaded_at across every DDM asset this
	// declaration references, or nil if it references no assets. The reconciler
	// stamps it onto the host declaration row's assets_updated_at so that editing
	// a referenced asset (which bumps its uploaded_at) changes the per-host
	// effective token and re-syncs the host, even when the declaration's own
	// content/token is unchanged. Mirrors HasFleetVariables/VariablesUpdatedAt.
	AssetsUpdatedAt *time.Time

	// uploaded_at of the custom activation attached to this declaration, if any.
	ActivationUpdatedAt *time.Time
}

// AppleLabeledEntity implementation.
func (d *AppleDeclarationForReconcile) GetTeamID() uint { return d.TeamID }

func (d *AppleDeclarationForReconcile) GetIncludeMode() AppleProfileIncludeMode { return d.IncludeMode }

func (d *AppleDeclarationForReconcile) GetIncludeLabels() []AppleProfileLabelRef {
	return d.IncludeLabels
}

func (d *AppleDeclarationForReconcile) GetExcludeLabels() []AppleProfileLabelRef {
	return d.ExcludeLabels
}

// HasBrokenLabel: see AppleProfileForReconcile.HasBrokenLabel.
func (d *AppleDeclarationForReconcile) HasBrokenLabel() bool {
	return anyMDMLabelBroken(d.IncludeLabels) || anyMDMLabelBroken(d.ExcludeLabels)
}

// MDMAppleFileVaultSummary reports the number of macOS hosts being managed with Apples disk
// encryption profiles. Each host may be counted in only one of six mutually-exclusive categories:
// Verified, Verifying, ActionRequired, Enforcing, Failed, RemovingEnforcement.
type MDMAppleFileVaultSummary struct {
	Verified            uint `json:"verified" db:"verified"`
	Verifying           uint `json:"verifying" db:"verifying"`
	ActionRequired      uint `json:"action_required" db:"action_required"`
	Enforcing           uint `json:"enforcing" db:"enforcing"`
	Failed              uint `json:"failed" db:"failed"`
	RemovingEnforcement uint `json:"removing_enforcement" db:"removing_enforcement"`
}

// MDMAppleBootstrapPackageSummary reports the number of hosts that are targeted to install the
// MDM bootstrap package. Each host may be counted in only one of three mutually-exclusive categories:
// Failed, Pending, or Installed.
type MDMAppleBootstrapPackageSummary struct {
	// Installed includes each host that has acknowledged the MDM command to install the bootstrap
	// package.
	Installed uint `json:"installed" db:"installed"`
	// Pending includes each host that has not acknowledged the MDM command to install the bootstrap
	// package or reported an error for such command.
	Pending uint `json:"pending" db:"pending"`
	// Failed includes each host that has reported an error for the MDM command to install the
	// bootstrap package.
	Failed uint `json:"failed" db:"failed"`
}

// MDMAppleFleetdConfig contains the fields used to configure
// `fleetd` in macOS devices via a configuration profile.
type MDMAppleFleetdConfig struct {
	FleetURL      string
	EnrollSecret  string
	EnableScripts bool
}

// MDMCustomEnrollmentProfileItem represents an MDM enrollment profile item that
// contains custom fields.
type MDMCustomEnrollmentProfileItem struct {
	EndUserEmail string
}

// MDMApplePreassignProfilePayload is the payload accepted by the endpoint that
// preassigns profiles to hosts before generating corresponding teams for each
// unique set of profiles and assigning hosts to those teams and profiles. For
// example, puppet scripts use this.
type MDMApplePreassignProfilePayload struct {
	ExternalHostIdentifier string `json:"external_host_identifier"`
	HostUUID               string `json:"host_uuid"`
	Profile                []byte `json:"profile"`
	Group                  string `json:"group"`
	Exclude                bool   `json:"exclude"`
}

// HexMD5Hash returns the hex-encoded MD5 hash of the profile. Note that MD5 is
// broken and we should consider moving to a better hash, but it needs to match
// the hashing algorithm used by the Mysql database for profiles (SHA2 would be
// an option: https://dev.mysql.com/doc/refman/5.7/en/encryption-functions.html#function_sha2).
func (p MDMApplePreassignProfilePayload) HexMD5Hash() string {
	sum := md5.Sum(p.Profile) //nolint: gosec

	// mysql's HEX function returns uppercase
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// MDMApplePreassignHostProfiles represents the set of profiles that were
// pre-assigned to a given host identified by its UUID.
type MDMApplePreassignHostProfiles struct {
	HostUUID string
	Profiles []MDMApplePreassignProfile
}

// MDMApplePreassignProfile represents a single profile pre-assigned to a host.
type MDMApplePreassignProfile struct {
	Profile    []byte
	Group      string
	HexMD5Hash string
	Exclude    bool
}

// MDMAppleSettingsPayload describes the payload accepted by the endpoint to
// update specific MDM macos settings for a team (or no team).
type MDMAppleSettingsPayload struct {
	TeamID               *uint `json:"team_id" renameto:"fleet_id"`
	EnableDiskEncryption *bool `json:"enable_disk_encryption"`
}

// AuthzType implements authz.AuthzTyper.
func (p MDMAppleSettingsPayload) AuthzType() string {
	return "mdm_apple_settings"
}

// MDMAppleSetupPayload describes the payload accepted by the endpoint to
// update specific MDM macos setup values for a team (or no team).
type MDMAppleSetupPayload struct {
	TeamID                                            *uint   `json:"team_id" renameto:"fleet_id"`
	EnableEndUserAuthentication                       *bool   `json:"enable_end_user_authentication"`
	EnableReleaseDeviceManually                       *bool   `json:"enable_release_device_manually" renameto:"apple_enable_release_device_manually"`
	ManualAgentInstall                                *bool   `json:"manual_agent_install" renameto:"macos_manual_agent_install"`
	RequireAllSoftware                                *bool   `json:"require_all_software_macos"`
	RequireAllSoftwareWindows                         *bool   `json:"require_all_software_windows"`
	MacOSEnableBootstrapPackageDuringManualEnrollment *bool   `json:"macos_enable_bootstrap_package_during_manual_enrollment"`
	MacOSEnableBootstrapPackageDuringMigration        *bool   `json:"macos_enable_bootstrap_package_during_migration"`
	LockEndUserInfo                                   *bool   `json:"lock_end_user_info"`
	EnableManagedLocalAccount                         *bool   `json:"enable_managed_local_account" renameto:"enable_create_local_admin_account"`
	EndUserLocalAccountType                           *string `json:"end_user_local_account_type"`
}

// AuthzType implements authz.AuthzTyper.
func (p MDMAppleSetupPayload) AuthzType() string {
	return "mdm_apple_settings"
}

// Validate validates the MDMAppleSetupPayload and updates the provided MacOSSetup with the new values if they are valid.
// It returns an error if any of the values are invalid, and a boolean indicating whether any updates were made to the MacOSSetup.
func (p MDMAppleSetupPayload) Validate(macOSSetupConfig *MacOSSetup) (didUpdate bool, err error) {
	if p.EndUserLocalAccountType != nil {
		if !IsValidPrimaryAccountType(*p.EndUserLocalAccountType) {
			return false, NewInvalidArgumentError("end_user_local_account_type", `only "admin", "standard", and "none" are supported`)
		}
		if PrimaryAccountType(*p.EndUserLocalAccountType).RequiresLocalAdminAccount() && (!macOSSetupConfig.EnableManagedLocalAccount.Valid || !macOSSetupConfig.EnableManagedLocalAccount.Value) {
			return false, NewInvalidArgumentError("enable_create_local_admin_account", fmt.Sprintf(`enable_create_local_admin_account is required to be enabled when using %q for the end_user_local_account_type`, *p.EndUserLocalAccountType))
		}

		if !macOSSetupConfig.EndUserLocalAccountType.Valid || macOSSetupConfig.EndUserLocalAccountType.Value != *p.EndUserLocalAccountType {
			macOSSetupConfig.EndUserLocalAccountType = optjson.SetString(*p.EndUserLocalAccountType)
			didUpdate = true
		}
	}
	return didUpdate, nil
}

// HostDEPAssignment represents a row in the host_dep_assignments table.
type HostDEPAssignment struct {
	// HostID is the id of the host in Fleet.
	HostID uint `db:"host_id" json:"-"`
	// AddedAt is the timestamp when Fleet was notified that device was added to the Fleet MDM
	// server in Apple Business (AB).
	AddedAt time.Time `db:"added_at" json:"added_at"`
	// DeletedAt is the timestamp  when Fleet was notified that device was deleted from the Fleet
	// MDM server in Apple Business (AB).
	DeletedAt *time.Time `db:"deleted_at" json:"deleted_at"`
	// ABMTokenID is the ID of the AB token that was used to make this DEP assignment.
	ABMTokenID *uint `db:"abm_token_id" json:"abm_token_id" renameto:"ab_token_id"`
	// MDMMigrationDeadline is the deadline for the MDM migration received from ABM on the host's
	// most recent sync.
	MDMMigrationDeadline *time.Time `db:"mdm_migration_deadline" json:"mdm_migration_deadline,omitempty"`
	// MDMMigrationCompleted is the value of MDMMigrationDeadline when the host completed its
	// Migration. Not a timestamp but a marker that the host completed a Migration; once set, the
	// host is not considered to be migrating again until its ABM assignment is removed.
	MDMMigrationCompleted *time.Time `db:"mdm_migration_completed" json:"mdm_migration_completed,omitempty"`
	// ProfileUUID is the UUID of the enrollment profile last assigned by Fleet via ABM.
	ProfileUUID *string `db:"profile_uuid" json:"profile_uuid,omitempty"`
	// AssignProfileResponse is the status returned by Apple when Fleet last
	// assigned the enrollment profile (SUCCESS, FAILED, NOT_ACCESSIBLE, THROTTLED).
	AssignProfileResponse *DEPAssignProfileResponseStatus `db:"assign_profile_response" json:"assign_profile_response,omitempty"`
	// ResponseUpdatedAt is the timestamp when AssignProfileResponse was last updated.
	ResponseUpdatedAt *time.Time `db:"response_updated_at" json:"response_updated_at,omitempty"`
	// HardwareSerial is omitted from JSON to avoid overpopulating old responses.
	HardwareSerial string `db:"hardware_serial" json:"-"`
}

func (h *HostDEPAssignment) IsDEPAssignedToFleet() bool {
	if h == nil {
		return false
	}
	return h.HostID > 0 && !h.AddedAt.IsZero() && h.DeletedAt == nil
}

type DEPAssignProfileResponseStatus string

const (
	DEPAssignProfileResponseSuccess       DEPAssignProfileResponseStatus = "SUCCESS"
	DEPAssignProfileResponseNotAccessible DEPAssignProfileResponseStatus = "NOT_ACCESSIBLE"
	DEPAssignProfileResponseFailed        DEPAssignProfileResponseStatus = "FAILED"
	DEPAssignProfileResponseThrottled     DEPAssignProfileResponseStatus = "THROTTLED"
)

// DEPDeviceErrorType describes why Fleet could not retrieve a host's DEP
// device details from Apple, for the dep_device_error attribute of the
// dep_assignment endpoint. It is empty when there was no error.
type DEPDeviceErrorType string

const (
	// DEPDeviceErrorTokenInvalid means Apple rejected the ABM token itself
	// (token_rejected or signature_invalid).
	DEPDeviceErrorTokenInvalid DEPDeviceErrorType = "TOKEN_INVALID"
	// DEPDeviceErrorTermsExpired means Apple's terms and conditions have
	// changed and must be accepted for this ABM token.
	DEPDeviceErrorTermsExpired DEPDeviceErrorType = "TERMS_EXPIRED"
	// DEPDeviceErrorNotFound means Apple's response did not include the
	// requested serial number, i.e. the host is not (or no longer) assigned
	// to this ABM token.
	DEPDeviceErrorNotFound DEPDeviceErrorType = "NOT_FOUND"
	// DEPDeviceErrorServerError means Apple's DEP API returned a 5xx status.
	DEPDeviceErrorServerError DEPDeviceErrorType = "SERVER_ERROR"
	// DEPDeviceErrorUnavailable is a catch-all for any other failure to reach
	// or get a response from Apple's DEP API (e.g. network error, timeout).
	DEPDeviceErrorUnavailable DEPDeviceErrorType = "UNAVAILABLE"
)

// Message returns a human-readable description of the error, suitable for
// display to an end user (e.g. as the dep_device_error attribute of the
// dep_assignment endpoint).
func (e DEPDeviceErrorType) Message() string {
	switch e {
	case DEPDeviceErrorTokenInvalid:
		return "Fleet can't connect to Apple Business. An admin needs to renew the AB token."
	case DEPDeviceErrorTermsExpired:
		return "Apple Business terms/conditions have changed. An admin must accept them."
	case DEPDeviceErrorNotFound:
		return "Fleet can't find this host in Apple Business. It may have been removed or assigned to a different MDM server."
	case DEPDeviceErrorServerError:
		return "Apple's servers are temporarily unavailable. Please try again later."
	default:
		return "Fleet can't retrieve data from Apple right now. Please try again later."
	}
}

// NanoEnrollment represents a row in the nano_enrollments table managed by
// nanomdm. It is meant to be used internally by the server, not to be returned
// as part of endpoints, and as a precaution its json-encoding is explicitly
// ignored.
type NanoEnrollment struct {
	ID               string `json:"-" db:"id"`
	DeviceID         string `json:"-" db:"device_id"`
	Type             string `json:"-" db:"type"`
	Enabled          bool   `json:"-" db:"enabled"`
	TokenUpdateTally int    `json:"-" db:"token_update_tally"`
}

// NanoUser represents a row in the nano_users table of Managed Users, managed by
// nanomdm. It is meant to be used internally by the server, not to be returned
// as part of endpoints, and as a precaution its json-encoding is explicitly
// ignored.
type NanoUser struct {
	ID            string `json:"-" db:"id"`
	DeviceID      string `json:"-" db:"device_id"`
	UserShortName string `json:"-" db:"user_short_name"`
	UserLongName  string `json:"-" db:"user_long_name"`
}

// MDMAppleCommand represents an MDM Apple command that has been enqueued for
// execution. It is similar to MDMAppleCommandResult, but a separate struct is
// used as there are plans to evolve the `fleetctl get mdm-commands` command
// output in the future to list one row per command instead of one per
// command-host combination, and this fleetctl command is the only use of this
// struct at the moment. Also, it is filled a bit differently than what we do
// in MDMAppleCommandResult, since it needs to join with the hosts in the
// query to make authorization (retrieving the team id) manageable.
//
// https://github.com/fleetdm/fleet/issues/11008#issuecomment-1503466119
type MDMAppleCommand struct {
	// DeviceID is the MDM enrollment ID. This is the same as the host UUID.
	DeviceID string `json:"device_id" db:"device_id"`
	// CommandUUID is the unique identifier of the command.
	CommandUUID string `json:"command_uuid" db:"command_uuid"`
	// UpdatedAt is the last update timestamp of the command result.
	UpdatedAt time.Time `json:"updated_at" db:"updated_at"`
	// RequestType is the command's request type, which is basically the
	// command name.
	RequestType string `json:"request_type" db:"request_type"`
	// Status is the command status. One of Acknowledged, Error, or NotNow.
	Status string `json:"status" db:"status"`
	// Hostname is the hostname of the host that executed the command.
	Hostname string `json:"hostname" db:"hostname"`
	// TeamID is the host's team, null if the host is in no team. This is used
	// to authorize the user to see the command, it is not returned as part of
	// the response payload.
	TeamID *uint `json:"-" db:"team_id"`
	// Name is the optional human-readable name of the command, used for indicating the profile added/removed, if any.
	Name *string `json:"name" db:"name"`
}

// MDMAppleSetupAssistant represents the setup assistant set for a given team
// or no team.
type MDMAppleSetupAssistant struct {
	ID         uint            `json:"-" db:"id"`
	TeamID     *uint           `json:"team_id" renameto:"fleet_id" db:"team_id"`
	Name       string          `json:"name" db:"name"`
	Profile    json.RawMessage `json:"enrollment_profile" db:"profile"`
	UploadedAt time.Time       `json:"uploaded_at" db:"uploaded_at"`
}

// AuthzType implements authz.AuthzTyper.
func (a MDMAppleSetupAssistant) AuthzType() string {
	return "mdm_apple_setup_assistant"
}

// ProfileMatcher defines the methods required to preassign and retrieve MDM
// profiles for matching with teams and associating with hosts. A Redis-based
// implementation is used in production.
type ProfileMatcher interface {
	PreassignProfile(ctx context.Context, payload MDMApplePreassignProfilePayload) error
	RetrieveProfiles(ctx context.Context, externalHostIdentifier string) (MDMApplePreassignHostProfiles, error)
}

// SCEPIdentityCertificate represents a certificate issued during MDM
// enrollment.
type SCEPIdentityCertificate struct {
	Serial         string    `db:"serial"`
	NotValidAfter  time.Time `db:"not_valid_after"`
	CertificatePEM []byte    `db:"certificate_pem"`
}

// SCEPIdentityAssociation represents an association between an identity
// certificate an a specific host.
type SCEPIdentityAssociation struct {
	HostUUID         string `db:"host_uuid"`
	SHA256           string `db:"sha256"`
	EnrollReference  string `db:"enroll_reference"`
	RenewCommandUUID string `db:"renew_command_uuid"`
	// EnrolledFromMigration is used for devices migrated via datababse
	// dumps (ie: "touchless")
	EnrolledFromMigration bool `db:"enrolled_from_migration"`
	// EnrollmentType is nano_enrollment.type and should be examined to determine
	// the proper enrollment profile.
	EnrollmentType string `db:"type"`
	// DEPAssignedToFleet indicates whether the device is assigned to the fleet via AB.
	DEPAssignedToFleet bool `db:"dep_assigned_to_fleet"`
}

type DeviceInfoForACMERenewal struct {
	HostUUID       string `db:"host_uuid"`
	HardwareSerial string `db:"hardware_serial"`
	HardwareModel  string `db:"hardware_model"`
	OSVersion      string `db:"os_version"`
}

// MDMAppleDeclaration represents a DDM JSON declaration.
type MDMAppleDeclaration struct {
	// DeclarationUUID is the unique identifier of the declaration in
	// Fleet. Since we use the same endpoints for declarations and profiles:
	//    - This is marshalled as profile_uuid
	//    - The value has a prefix (TODO: @jahzielv to determine and document this)
	DeclarationUUID string `db:"declaration_uuid" json:"profile_uuid"`

	// TeamID is the id of the team with which the declaration is associated. A nil team id
	// represents a declaration that is not associated with any team.
	TeamID *uint `db:"team_id" json:"team_id" renameto:"fleet_id"`

	// Identifier corresponds to the "Identifier" key of the associated declaration.
	// Fleet requires that Identifier must be unique in combination with the Name and TeamID.
	Identifier string `db:"identifier" json:"identifier"`

	// Not persisted; carried so callers can tell a configuration from a
	// management declaration without re-parsing RawJSON.
	Type string `db:"-" json:"-"`

	// Name corresponds to the file name of the associated JSON declaration payload.
	// Fleet requires that Name must be unique in combination with the Identifier and TeamID.
	Name string `db:"name" json:"name"`

	// Description is free text written by the admin. It is not part of the
	// token, so changing it never re-delivers the declaration.
	Description string `db:"description" json:"description"`

	// Scope is the channel the declaration is delivered on, parsed from the
	// declaration's top-level PayloadScope. "System" (the default) targets the
	// device channel; "User" targets the user channel (macOS only).
	Scope PayloadScope `db:"scope" json:"scope"`

	// RawJSON is the raw JSON content of the declaration
	RawJSON json.RawMessage `db:"raw_json" json:"-"`

	// Token is used to identify if declaration needs to be re-applied.
	// It contains the checksum of the JSON contents and secrets updated timestamp (if secret variables are present).
	Token string `db:"token" json:"-"`

	// labels associated with this Declaration
	LabelsIncludeAll []ConfigurationProfileLabel `db:"-" json:"labels_include_all,omitempty"`
	LabelsIncludeAny []ConfigurationProfileLabel `db:"-" json:"labels_include_any,omitempty"`
	LabelsExcludeAny []ConfigurationProfileLabel `db:"-" json:"labels_exclude_any,omitempty"`

	// AssetReferenceUUIDs are the UUIDs of the DDM assets referenced by this
	// declaration, resolved from the declaration's asset references. Used to
	// populate mdm_apple_declaration_asset_references in the batch-set path.
	AssetReferenceUUIDs []string `db:"-" json:"-"`

	// Nil removes any stored activation on write, which is how one is cleared.
	Activation *MDMAppleCustomActivation `db:"-" json:"-"`

	Hidden bool `db:"hidden" json:"hidden"`

	CreatedAt           time.Time  `db:"created_at" json:"created_at"`
	UploadedAt          time.Time  `db:"uploaded_at" json:"uploaded_at"`
	SecretsUpdatedAt    *time.Time `db:"secrets_updated_at" json:"-"`
	VariablesUpdatedAt  *time.Time `db:"variables_updated_at" json:"-"`
	AssetsUpdatedAt     *time.Time `db:"assets_updated_at" json:"-"`
	ActivationUpdatedAt *time.Time `db:"activation_updated_at" json:"-"`
}

// Folds host-specific timestamps into the static content hash so a change to
// anything the declaration depends on moves the token.
func EffectiveDDMToken(staticToken string, variablesUpdatedAt, assetsUpdatedAt, activationUpdatedAt *time.Time) string {
	if variablesUpdatedAt == nil && assetsUpdatedAt == nil && activationUpdatedAt == nil {
		return staticToken
	}
	// Order and format must match MDMAppleDDMDeclarationsToken's CONCAT exactly,
	// or every host re-syncs on every check-in.
	hasher := md5.New() // nolint:gosec // used for declarative management token
	hasher.Write([]byte(staticToken))
	if variablesUpdatedAt != nil {
		hasher.Write([]byte(variablesUpdatedAt.Format("2006-01-02 15:04:05.000000")))
	}
	if assetsUpdatedAt != nil {
		hasher.Write([]byte(assetsUpdatedAt.Format("2006-01-02 15:04:05.000000")))
	}
	if activationUpdatedAt != nil {
		hasher.Write([]byte(activationUpdatedAt.Format("2006-01-02 15:04:05.000000")))
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

type MDMAppleRawDeclaration struct {
	// Type is the "Type" field on the raw declaration JSON.
	Type       string `json:"Type"`
	Identifier string `json:"Identifier"`
	// PayloadScope is a Fleet extension (not part of Apple's DDM schema) . It is
	// parsed at upload (defaulting to "System") to set the scope column; the key is
	// left in raw_json and stripped only when the declaration is served to a device
	// so the delivered JSON stays valid Apple DDM (see handleConfigurationDeclaration).
	PayloadScope PayloadScope `json:"PayloadScope"`
}

// ScopeOrDefault returns the declaration's PayloadScope, defaulting to
// PayloadScopeSystem (device channel) when unset for backwards compatibility.
func (r *MDMAppleRawDeclaration) ScopeOrDefault() PayloadScope {
	if r.PayloadScope == "" {
		return PayloadScopeSystem
	}
	return r.PayloadScope
}

// ValidateScope ensures a user-provided top-level PayloadScope is one of the
// supported values. An empty scope is allowed (defaults to System).
func (r *MDMAppleRawDeclaration) ValidateScope() error {
	switch r.PayloadScope {
	case "", PayloadScopeSystem, PayloadScopeUser:
		return nil
	default:
		return NewInvalidArgumentError("PayloadScope", fmt.Sprintf("Invalid PayloadScope %q. Supported values are \"System\" and \"User\".", r.PayloadScope))
	}
}

// ForbiddenDeclTypes is a set of declaration types that are not allowed to be
// added by users into Fleet.
var ForbiddenDeclTypes = map[string]struct{}{
	"com.apple.configuration.watch.enrollment": {},
	"com.apple.configuration.account.google":   {},
	"com.apple.management.server-capabilities": {},
}

const (
	MDMAppleConfigurationTypePrefix = "com.apple.configuration."
	MDMAppleManagementTypePrefix    = "com.apple.management."

	// Apple's DeclarationBase caps Identifier at 64 octets. A longer one is
	// stored fine but rejected by the device at delivery.
	// https://developer.apple.com/documentation/devicemanagement/declarationbase
	MDMAppleDeclarationIdentifierMaxLen = 64
)

func (r *MDMAppleRawDeclaration) ValidateUserProvided() error {
	var err error

	if _, forbidden := ForbiddenDeclTypes[r.Type]; forbidden {
		return NewInvalidArgumentError(r.Type, r.Type+" is a forbidden declaration type.")
	}

	if r.Type == "com.apple.configuration.management.status-subscriptions" {
		return NewInvalidArgumentError(r.Type, "Declaration profile can't include status subscription type. To get host's vitals, please use queries and policies.")
	}

	if r.Type == "com.apple.configuration.package" {
		return NewInvalidArgumentError(r.Type, "Declaration profile can't include software management types. To manage software, please use the Software tab.")
	}

	if !strings.HasPrefix(r.Type, MDMAppleConfigurationTypePrefix) && !strings.HasPrefix(r.Type, MDMAppleManagementTypePrefix) {
		return NewInvalidArgumentError(r.Type, "Only configuration declarations (com.apple.configuration.) and management declarations (com.apple.management.) are supported.")
	}

	if len(r.Identifier) > MDMAppleDeclarationIdentifierMaxLen {
		return NewInvalidArgumentError("Identifier", fmt.Sprintf(
			"Identifier must be %d bytes or fewer.", MDMAppleDeclarationIdentifierMaxLen,
		))
	}

	return err
}

func GetRawDeclarationValues(raw []byte) (*MDMAppleRawDeclaration, error) {
	var rawDecl MDMAppleRawDeclaration
	if err := json.Unmarshal(raw, &rawDecl); err != nil {
		return nil, NewInvalidArgumentError("declaration", fmt.Sprintf("Couldn't add. The file should include valid JSON: %s", err)).WithStatus(http.StatusBadRequest)
	}

	return &rawDecl, nil
}

// Any type under this prefix is accepted, not just com.apple.activation.simple,
// so new Apple activation types don't need a Fleet change.
const MDMAppleActivationTypePrefix = "com.apple.activation."

// A custom activation stored against the configuration declaration it
// activates. Not to be confused with MDMAppleDDMActivation, Apple's wire format.
// MDMAppleActivationAction tells SetOrUpdateMDMAppleDeclaration what to do with
// the declaration's activation. The write is otherwise a full replace, so
// without this an edit that doesn't mention the activation would delete it.
type MDMAppleActivationAction int

const (
	// MDMAppleActivationKeep keeps the currently stored activation untouched,
	// including its Fleet variable associations.
	MDMAppleActivationKeep MDMAppleActivationAction = iota
	// MDMAppleActivationApply writes declaration.Activation, removing the stored
	// one when it is nil.
	MDMAppleActivationApply
)

type MDMAppleCustomActivation struct {
	ActivationUUID          string          `db:"activation_uuid"`
	TeamID                  uint            `db:"team_id"`
	Identifier              string          `db:"identifier"`
	RawJSON                 json.RawMessage `db:"raw_json"`
	DeclarationUUID         string          `db:"declaration_uuid"`
	ConfigurationIdentifier string          `db:"configuration_identifier"`
	SecretsUpdatedAt        *time.Time      `db:"secrets_updated_at"`
	CreatedAt               time.Time       `db:"created_at"`
	UploadedAt              time.Time       `db:"uploaded_at"`

	FleetVariables []FleetVarName `db:"-"`
}

// The fields of an activation declaration used for validation. Everything
// else, Payload.Predicate included, is stored and served verbatim.
type MDMAppleRawActivation struct {
	Type       string `json:"Type"`
	Identifier string `json:"Identifier"`
	Payload    struct {
		// Apple allows several; Fleet allows exactly the configuration the
		// activation is uploaded with.
		StandardConfigurations []string `json:"StandardConfigurations"`
	} `json:"Payload"`
}

func GetRawActivationValues(raw []byte) (*MDMAppleRawActivation, error) {
	var rawAct MDMAppleRawActivation
	if err := json.Unmarshal(raw, &rawAct); err != nil {
		return nil, NewInvalidArgumentError("activation", fmt.Sprintf("Couldn't add. The activation should include valid JSON: %s", err)).WithStatus(http.StatusBadRequest)
	}

	return &rawAct, nil
}

func (r *MDMAppleRawActivation) ValidateUserProvided(configurationIdentifier string) error {
	invalid := &InvalidArgumentError{}

	if strings.TrimSpace(r.Type) == "" {
		invalid.Append("Type", "The custom activation must include a Type.")
	} else if !strings.HasPrefix(r.Type, MDMAppleActivationTypePrefix) {
		invalid.Append("Type", fmt.Sprintf("Only activation declarations (%s) are supported.", MDMAppleActivationTypePrefix))
	}

	switch {
	case strings.TrimSpace(r.Identifier) == "":
		invalid.Append("Identifier", "The custom activation must include an Identifier.")
	case len(r.Identifier) > MDMAppleDeclarationIdentifierMaxLen:
		invalid.Append("Identifier", fmt.Sprintf(
			"Identifier must be %d bytes or fewer.", MDMAppleDeclarationIdentifierMaxLen,
		))
	}

	switch configs := r.Payload.StandardConfigurations; {
	case len(configs) == 0:
		invalid.Append("StandardConfigurations", "The custom activation must reference the identifier of the configuration profile used to upload it.")
	case len(configs) > 1:
		invalid.Append("StandardConfigurations", "The custom activation can only have one referenced configuration profile. Learn more: https://fleetdm.com/learn-more-about/ddm-activations")
	case configs[0] != configurationIdentifier:
		invalid.Append("StandardConfigurations", fmt.Sprintf(
			"The custom activation must reference the identifier of the configuration profile used to upload it. Expected %q, got %q.",
			configurationIdentifier, configs[0],
		))
	}

	if invalid.HasErrors() {
		return invalid
	}

	return nil
}

// MDMAppleHostDeclaration represents the state of a declaration on a host
type MDMAppleHostDeclaration struct {
	// HostUUID is the uuid of the host affected by this declaration
	HostUUID string `db:"host_uuid" json:"-"`

	// DeclarationUUID is the unique identifier of the declaration in
	// Fleet. Since we use the same endpoints for declarations and profiles:
	//    - This is marshalled as profile_uuid
	//    - The value has a prefix (TODO: @jahzielv to determine and document this)
	DeclarationUUID string `db:"declaration_uuid" json:"profile_uuid"`

	// Name corresponds to the file name of the associated JSON declaration payload.
	Name string `db:"declaration_name" json:"name"`

	// Identifier corresponds to the "Identifier" key of the associated declaration.
	Identifier string `db:"declaration_identifier" json:"-"`

	// Status represent the current state of the declaration, as known by the Fleet server.
	Status *MDMDeliveryStatus `db:"status" json:"status"`

	// Operation type represents the operation being performed.
	OperationType MDMOperationType `db:"operation_type" json:"operation_type"`

	// Detail contains any messages that must be surfaced to the user,
	// either by the MDM protocol or the Fleet server.
	Detail string `db:"detail" json:"detail"`

	// Token is used to identify if declaration needs to be re-applied.
	// It contains the checksum of the JSON contents and secrets updated timestamp (if secret variables are present).
	Token string `db:"token" json:"-"`

	// SecretsUpdatedAt is the timestamp when the secrets were last updated or when this declaration was uploaded.
	SecretsUpdatedAt *time.Time `db:"secrets_updated_at" json:"-"`

	// VariablesUpdatedAt tracks when the Fleet variable values for this host
	// were last computed. Non-null only for declarations that use Fleet variables.
	VariablesUpdatedAt *time.Time `db:"variables_updated_at" json:"-"`

	// AssetsUpdatedAt tracks when the Fleet asset values for this host
	// were last computed. Non-null only for declarations that use Fleet assets.
	AssetsUpdatedAt *time.Time `db:"assets_updated_at" json:"-"`

	// ActivationUpdatedAt tracks the uploaded_at of this declaration's custom
	// activation. Non-null only for declarations that have one.
	ActivationUpdatedAt *time.Time `db:"activation_updated_at" json:"-"`

	// Scope is the channel this declaration is delivered on for the host,
	// mirrored from the declaration's scope so the DDM serving queries can
	// filter per channel. "System" (default) is the device channel, "User" the
	// user channel.
	Scope PayloadScope `db:"scope" json:"-"`
}

func (p MDMAppleHostDeclaration) Equal(other MDMAppleHostDeclaration) bool {
	statusEqual := p.Status == nil && other.Status == nil || p.Status != nil && other.Status != nil && *p.Status == *other.Status
	secretsEqual := p.SecretsUpdatedAt == nil && other.SecretsUpdatedAt == nil || p.SecretsUpdatedAt != nil && other.SecretsUpdatedAt != nil && p.SecretsUpdatedAt.Equal(*other.SecretsUpdatedAt)
	varsEqual := p.VariablesUpdatedAt == nil && other.VariablesUpdatedAt == nil || p.VariablesUpdatedAt != nil && other.VariablesUpdatedAt != nil && p.VariablesUpdatedAt.Equal(*other.VariablesUpdatedAt)
	assetsEqual := p.AssetsUpdatedAt == nil && other.AssetsUpdatedAt == nil || p.AssetsUpdatedAt != nil && other.AssetsUpdatedAt != nil && p.AssetsUpdatedAt.Equal(*other.AssetsUpdatedAt)
	activationEqual := p.ActivationUpdatedAt == nil && other.ActivationUpdatedAt == nil || p.ActivationUpdatedAt != nil && other.ActivationUpdatedAt != nil && p.ActivationUpdatedAt.Equal(*other.ActivationUpdatedAt)
	return statusEqual &&
		p.HostUUID == other.HostUUID &&
		p.DeclarationUUID == other.DeclarationUUID &&
		p.Name == other.Name &&
		p.Identifier == other.Identifier &&
		p.OperationType == other.OperationType &&
		p.Detail == other.Detail &&
		p.Token == other.Token &&
		p.Scope == other.Scope &&
		secretsEqual &&
		varsEqual &&
		assetsEqual &&
		activationEqual
}

func NewMDMAppleDeclaration(raw []byte, teamID *uint, name string, declType, ident string) *MDMAppleDeclaration {
	var decl MDMAppleDeclaration

	decl.Identifier = ident
	decl.Name = name
	decl.Type = declType
	decl.RawJSON = raw
	decl.TeamID = teamID

	return &decl
}

// MDMAppleDDMActivationForDelivery is a stored custom activation together with
// the per-host timestamps needed to compute its ServerToken.
type MDMAppleDDMActivationForDelivery struct {
	// Nil when the host asked for an activation Fleet synthesizes; the LEFT
	// JOIN yields NULL there, which json.RawMessage can't scan.
	RawJSON                 []byte `db:"raw_json"`
	ConfigurationIdentifier string `db:"configuration_identifier"`
	Token                   string `db:"token"`
	// ActivationToken is the custom activation's own token, empty when Fleet
	// synthesizes the activation. Must match what the manifest advertised.
	ActivationToken     *string    `db:"activation_token"`
	VariablesUpdatedAt  *time.Time `db:"variables_updated_at"`
	AssetsUpdatedAt     *time.Time `db:"assets_updated_at"`
	ActivationUpdatedAt *time.Time `db:"activation_updated_at"`
	DeclarationUUID     string     `db:"declaration_uuid"`
}

// Suffix Fleet appends to a declaration's UUID when synthesizing an activation.
const MDMAppleGeneratedActivationSuffix = ".activation"

// MDMAppleDDMTokensResponse is the response from the DDM tokens endpoint.
//
// https://developer.apple.com/documentation/devicemanagement/tokensresponse
type MDMAppleDDMTokensResponse struct {
	SyncTokens MDMAppleDDMDeclarationsToken
}

// MDMAppleDDMDeclarationsToken is dictionary describes the state of declarations on the server.
//
// https://developer.apple.com/documentation/devicemanagement/synchronizationtokens
type MDMAppleDDMDeclarationsToken struct {
	DeclarationsToken string `db:"token"`
	// Timestamp must JSON marshal to format YYYY-mm-ddTHH:MM:SSZ
	Timestamp time.Time `db:"latest_created_timestamp"`
}

// MDMAppleDDMDeclarationItemsResponse is the response from the DDM declaration items endpoint.
//
// https://developer.apple.com/documentation/devicemanagement/declarationitemsresponse
type MDMAppleDDMDeclarationItemsResponse struct {
	Declarations      MDMAppleDDMManifestItems
	DeclarationsToken string
}

// MDMAppleDDMManifestItems is a dictionary that contains the lists of declarations available on the
// server.
//
// https://developer.apple.com/documentation/devicemanagement/declarationitemsresponse/manifestdeclarationitems
type MDMAppleDDMManifestItems struct {
	Activations    []MDMAppleDDMManifest
	Assets         []MDMAppleDDMManifest
	Configurations []MDMAppleDDMManifest
	Management     []MDMAppleDDMManifest
}

// MDMAppleDDMManifest is a dictionary that describes a declaration.
//
// https://developer.apple.com/documentation/devicemanagement/declarationitemsresponse/manifestdeclarationitems
type MDMAppleDDMManifest struct {
	Identifier  string
	ServerToken string
}

// MDMAppleDDMDeclarationItem represents a declaration item in the datastore. It is used to
// construct the DDM `declaration-items` endpoint response.
//
// https://developer.apple.com/documentation/devicemanagement/declarationitemsresponse
type MDMAppleDDMDeclarationItem struct {
	DeclarationUUID string    `db:"declaration_uuid"`
	Identifier      string    `db:"identifier"`
	ServerToken     string    `db:"token"`
	Status          *string   `db:"status"`
	OperationType   *string   `db:"operation_type"`
	UploadedAt      time.Time `db:"uploaded_at"`
	// VariablesUpdatedAt is not part of the DDM profile, but part of the host-ddm tuple, as the variables'
	// values depend on the host. It is used to compute the token for the DDM for a specific host, as the
	// ServerToken field is just for the static token of the DDM.
	VariablesUpdatedAt *time.Time `db:"variables_updated_at"`
	// AssetsUpdatedAt is not part of the DDM profile, but part of the host-ddm tuple, as the assets'
	// values depend on the host. It is used to compute the token for the DDM for a specific host, as the
	// ServerToken field is just for the static token of the DDM.
	AssetsUpdatedAt     *time.Time `db:"assets_updated_at"`
	ActivationUpdatedAt *time.Time `db:"activation_updated_at"`
	DeclarationType     *string    `db:"declaration_type"`
	// RawJSON is conditionally loaded only for declarations that use Fleet
	// variables (variables_updated_at IS NOT NULL and operation_type = 'install')
	// so that handleDeclarationItems can check variable resolution without an
	// extra query.
	RawJSON *json.RawMessage `db:"raw_json"`
}

// MDMAppleDDMActivationItem is a custom activation as the manifest needs it:
// its own identifier and token, plus enough to know whether its Fleet variables
// resolve for a host. Kept apart from MDMAppleDDMDeclarationItem so the
// activation section of the manifest is built from activation data rather than
// columns carried along on each declaration row.
type MDMAppleDDMActivationItem struct {
	DeclarationUUID string `db:"declaration_uuid"`
	Identifier      string `db:"identifier"`
	// Token is the activation's own token, hex-encoded.
	Token   string `db:"token"`
	RawJSON []byte `db:"raw_json"`
	// HasFleetVariables covers both recorded Fleet variables and custom host
	// vitals, which are only detectable by scanning the body.
	HasFleetVariables bool `db:"has_fleet_variables"`
}

// MDMAppleDDMDeclarationResponse represents a declaration in the datastore. It is used for the DDM
// `declaration/.../...` enpoint response.
//
// https://developer.apple.com/documentation/devicemanagement/declarationresponse
type MDMAppleDDMDeclarationResponse struct {
	Identifier  string          `db:"identifier"`
	Type        string          `db:"type"`
	Payload     json.RawMessage `db:"payload"`
	ServerToken string          `db:"server_token"`
}

// MDMAppleDDMStatusReport represents a report of the device's current state.
//
// https://developer.apple.com/documentation/devicemanagement/statusreport
type MDMAppleDDMStatusReport struct {
	StatusItems MDMAppleDDMStatusItems `json:"StatusItems"`
	Errors      []MDMAppleDDMErrors    `json:"Errors"`
}

// MDMAppleDDMStatusItems are the status items for a report.
//
// https://developer.apple.com/documentation/devicemanagement/statusreport/statusitems
type MDMAppleDDMStatusItems struct {
	Management MDMAppleDDMStatusManagement `json:"management"`
}

// MDMAppleDDMStatusManagement represents status report of the client's
// processed declarations.
//
// https://developer.apple.com/documentation/devicemanagement/statusmanagementdeclarations
type MDMAppleDDMStatusManagement struct {
	Declarations MDMAppleDDMStatusDeclarations `json:"declarations"`
}

// MDMAppleDDMStatusDeclarations represents a collection of the client's
// processed declarations.
//
// https://developer.apple.com/documentation/devicemanagement/statusmanagementdeclarationsdeclarationsobject
type MDMAppleDDMStatusDeclarations struct {
	// Activations is an array of declarations that represent the client's
	// processed activation types.
	Activations []MDMAppleDDMStatusDeclaration `json:"activations"`
	// Configurations is an array of declarations that represent the
	// client's processed configuration types.
	Configurations []MDMAppleDDMStatusDeclaration `json:"configurations"`
	// Assets is an array of declarations that represent the client's
	// processed assets.
	Assets []MDMAppleDDMStatusDeclaration `json:"assets"`
	// Management is an array of declarations that represent the client's
	// processed declaration types.
	Management []MDMAppleDDMStatusDeclaration `json:"management"`
}

type MDMAppleDeclarationValidity string

const (
	MDMAppleDeclarationValid   MDMAppleDeclarationValidity = "valid"
	MDMAppleDeclarationInvalid MDMAppleDeclarationValidity = "invalid"
	MDMAppleDeclarationUnknown MDMAppleDeclarationValidity = "unknown"
)

// MDMAppleDDMStatusDeclaration represents a processed declaration for the client.
//
// https://developer.apple.com/documentation/devicemanagement/statusmanagementdeclarationsdeclarationobject
type MDMAppleDDMStatusDeclaration struct {
	// Active signals if the declaration is active on the device.
	Active bool `json:"active"`
	// Identifier is the identifier of the declaration this status report refers to.
	Identifier string `json:"identifier"`
	// Valid defines the validity of the declaration. If it's invalid, the
	// reasons property contains more details.
	Valid MDMAppleDeclarationValidity `json:"valid"`
	// ServerToken of the declaration this status report refers to.
	ServerToken string `json:"server-token"`
	// Reasons are the details of any client errors.
	Reasons []MDMAppleDDMStatusErrorReason `json:"reasons,omitempty"`
}

// A status report's error that contains the status item and the reasons for
// the error.
//
// https://developer.apple.com/documentation/devicemanagement/statusreport/error
type MDMAppleDDMErrors struct {
	// StatusItem is the status item that this error pertains to.
	StatusItem string `json:"StatusItem"`
	// Reasons is an array of reasons for the error.
	Reasons []MDMAppleDDMStatusErrorReason `json:"Reasons"`
}

// Reason codes Apple returns for activation predicates.
const (
	MDMAppleDDMReasonPredicate        = "Info.Predicate"
	MDMAppleDDMReasonActivationFailed = "Error.ActivationFailed"
)

// A status report that contains details about an error.
//
// https://developer.apple.com/documentation/devicemanagement/statusreason
type MDMAppleDDMStatusErrorReason struct {
	// Code is the error code for this error.
	Code string `json:"Code"`
	// Description is a short error description.
	Description string `json:"Description"`
	// Details is a dictionary that contains further details about this
	// error.
	Details map[string]any `json:"Details"`
}

// MDMAppleDDMActivationPayload represents the payload of an activation declaration.
//
// https://developer.apple.com/documentation/devicemanagement/activationsimple
type MDMAppleDDMActivationPayload struct {
	Predicate              string   `json:"Predicate"`
	StandardConfigurations []string `json:"StandardConfigurations"`
}

// MDMAppleDDMActivation represents the declaration of an activation. It combines the base
// declaation with the activation payload.
//
// https://developer.apple.com/documentation/devicemanagement/declarationbase
// https://developer.apple.com/documentation/devicemanagement/activationsimple
type MDMAppleDDMActivation struct {
	Identifier  string                       `json:"Identifier"`
	Payload     MDMAppleDDMActivationPayload `json:"Payload"`
	ServerToken string                       `json:"ServerToken"`
	Type        string                       `json:"Type"` // "com.apple.activation.simple"
}

const BootstrapPackageSignedURLExpiry = 6 * time.Hour

// MDMBootstrapPackageStore is the interface to store and retrieve bootstrap
// package files. Fleet supports storing to the database and to an S3 bucket.
type MDMBootstrapPackageStore interface {
	Get(ctx context.Context, packageID string) (io.ReadCloser, int64, error)
	Put(ctx context.Context, packageID string, content io.ReadSeeker) error
	Exists(ctx context.Context, packageID string) (bool, error)
	Cleanup(ctx context.Context, usedPackageIDs []string, removeCreatedBefore time.Time) (int, error)
	Sign(ctx context.Context, fileID string, expiresIn time.Duration) (string, error)
}

// MDMAppleMachineInfo is a [device's information][1] sent as part of an MDM enrollment profile request
//
// [1]: https://developer.apple.com/documentation/devicemanagement/machineinfo
type MDMAppleMachineInfo struct {
	IMEI                            string `plist:"IMEI,omitempty"`
	Language                        string `plist:"LANGUAGE,omitempty"`
	MandatorySoftwareUpdateRequired bool   `plist:"MANDATORY_SOFTWARE_UPDATE_REQUIRED,omitempty"`
	MDMCanRequestSoftwareUpdate     bool   `plist:"MDM_CAN_REQUEST_SOFTWARE_UPDATE"`
	MEID                            string `plist:"MEID,omitempty"`
	OSVersion                       string `plist:"OS_VERSION"`
	PairingToken                    string `plist:"PAIRING_TOKEN,omitempty"`
	Product                         string `plist:"PRODUCT"`
	Serial                          string `plist:"SERIAL"`
	SoftwareUpdateDeviceID          string `plist:"SOFTWARE_UPDATE_DEVICE_ID,omitempty"`
	SupplementalBuildVersion        string `plist:"SUPPLEMENTAL_BUILD_VERSION,omitempty"`
	SupplementalOSVersionExtra      string `plist:"SUPPLEMENTAL_OS_VERSION_EXTRA,omitempty"`
	UDID                            string `plist:"UDID"`
	Version                         string `plist:"VERSION"`
}

// appleProductRe matches an Apple product model identifier such as "MacBookPro18,3" or "iPhone10,1", capturing the
// alphabetic family prefix (group 1) and the numeric major version (group 2).
var appleProductRe = regexp.MustCompile(`^([A-Za-z]+)(\d+),\d+$`)

// appleSiliconMajorThreshold maps each traditional Mac product family to the first major
// version number that corresponds to an Apple Silicon model. Any major version equal to or
// greater than the threshold is Apple Silicon; lower versions are x86.
var appleSiliconMajorThreshold = map[string]int{
	// MacBookAir10,1 was the first Apple Silicon MacBook Air (M1, Late 2020).
	"MacBookAir": 10,
	// MacBookPro17,1 was the first Apple Silicon MacBook Pro (M1, Late 2020).
	"MacBookPro": 17,
	// Macmini9,1 was the first Apple Silicon Mac mini (M1, Late 2020).
	"Macmini": 9,
	// iMac21,1 was the first Apple Silicon iMac (M1, Early 2021).
	"iMac": 21,
}

// a11MajorThreshold maps each device (that we support and know has shipped with A11) to the first major version number.
var a11MajorThreshold = map[string]int{
	// iPhone 10,1 was the first iPhone with the A11 Bionic chip (iPhone 8, Late 2017).
	"iPhone": 10,
	// iPad 8,1 was the first iPad with the A11 Bionic chip (iPad Pro 11-inch, 2018).
	"iPad": 8,
}

func IsMacIdentifier(modelIdentifier string) (bool, string, int, error) {
	if strings.HasPrefix(modelIdentifier, "iPhone") ||
		strings.HasPrefix(modelIdentifier, "iPod") ||
		strings.HasPrefix(modelIdentifier, "iPad") {
		// If the model identifier starts with iPhone, iPod, or iPad, we'll return false with no
		// error; however, other non-Mac Apple devices will also return no, except for invalid product family strings
		return false, "", 0, nil
	}

	matches := appleProductRe.FindStringSubmatch(modelIdentifier)
	if matches == nil {
		return false, "", 0, fmt.Errorf("unrecognized product identifier format: %q", modelIdentifier)
	}

	family := matches[1]
	major, _ := strconv.Atoi(matches[2])

	if family == "Mac" ||
		family == "VirtualMac" ||
		family == "MacBook" ||
		family == "MacBookAir" ||
		family == "MacBookPro" ||
		family == "Macmini" ||
		family == "iMac" ||
		family == "iMacPro" ||
		family == "MacPro" {
		return true, family, major, nil
	}

	return false, "", 0, nil
}

func IsPrefixedIdentifier(modelIdentifier string, prefix string) (bool, string, int, error) {
	matches := appleProductRe.FindStringSubmatch(modelIdentifier)
	if matches == nil {
		return false, "", 0, fmt.Errorf("unrecognized product identifier format: %q", modelIdentifier)
	}

	if !strings.HasPrefix(modelIdentifier, prefix) {
		return false, "", 0, nil
	}

	family := matches[1]
	major, _ := strconv.Atoi(matches[2])
	return true, family, major, nil
}

// IsMacAppleSilicon determines whether the device is an Apple Silicon Mac. If the model identifier
// starts with iPhone, iPod, or iPad, it returns false with no error; however, other non-Mac Apple
// devices like AppleTV will return an error.
func IsMacAppleSilicon(modelIdentifier string) (bool, error) {
	isMac, family, major, err := IsMacIdentifier(modelIdentifier)
	if err != nil {
		return false, err
	}
	if !isMac {
		return false, nil
	}

	// Model identifiers starting with "Mac" immediately followed by a digit (e.g. "Mac13,1")
	// represent the unified naming scheme Apple adopted for Apple Silicon products such as the
	// Mac Studio and the M2/M3/M4-era Mac Pro. All such identifiers are Apple Silicon.
	if family == "Mac" {
		return true, nil
	}

	// MacBook (no suffix), iMacPro, and MacPro were all discontinued before Apple Silicon
	// was introduced; every model in these families is x86.
	switch family {
	case "MacBook", "iMacPro", "MacPro":
		return false, nil
	}

	threshold, ok := appleSiliconMajorThreshold[family]
	if !ok {
		return false, nil
	}

	return major >= threshold, nil
}

func IsA11ChipDevice(modelIdentifier string) (bool, error) {
	isIPhone, iPhoneFamily, iPhoneMajor, err := IsPrefixedIdentifier(modelIdentifier, "iPhone")
	if err != nil {
		return false, err
	}
	isIPad, iPadFamily, iPadMajor, err := IsPrefixedIdentifier(modelIdentifier, "iPad")
	if err != nil {
		return false, err
	}

	if !isIPhone && !isIPad {
		return false, nil
	}

	major := iPhoneMajor
	family := iPhoneFamily
	if isIPad {
		major = iPadMajor
		family = iPadFamily
	}

	threshold, ok := a11MajorThreshold[family]
	if !ok {
		return false, nil
	}

	return major >= threshold, nil
}

// MDMAppleAccountDrivenUserEnrollDeviceInfo is a more minimal version of DeviceInfo sent on Account
// Driven User Enrollment requests[1] that only describes the base product attempting enrollment.
//
// [1]: https://developer.apple.com/documentation/devicemanagement/implementing-the-simple-authentication-user-enrollment-flow#Attempt-the-first-enrollment
type MDMAppleAccountDrivenUserEnrollDeviceInfo struct {
	Version  string `plist:"VERSION"`
	Product  string `plist:"PRODUCT"`
	Language string `plist:"LANGUAGE,omitempty"`
	// The following keys are not described in the documentation above but have been observed in practice
	OSVersion                string `plist:"OS_VERSION,omitempty"`
	SoftwareUpdateDeviceID   string `plist:"SOFTWARE_UPDATE_DEVICE_ID,omitempty"`
	SupplementalBuildVersion string `plist:"SUPPLEMENTAL_BUILD_VERSION,omitempty"`
}

// MDMAppleSoftwareUpdateRequiredCode is the [code][1] specified by Apple to indicate that the device
// needs to perform a software update before enrollment and setup can proceed.
//
// [1]: https://developer.apple.com/documentation/devicemanagement/errorcodesoftwareupdaterequired
const MDMAppleSoftwareUpdateRequiredCode = "com.apple.softwareupdate.required"

// MDMAppleSoftwareUpdateRequiredDetails is the [details][1] specified by Apple for the
// required software update.
//
// Apple's schema also defines an optional BuildVersion key, but we deliberately omit it:
// GDMF often publishes multiple concurrent builds of the same OS version that all list the
// same device, and pinning a build the device's software update client won't resolve makes
// the mandatory update fail during Setup Assistant. Sending only OSVersion lets the device
// pick the right build.
//
// [1]: https://developer.apple.com/documentation/devicemanagement/errorcodesoftwareupdaterequired/details
type MDMAppleSoftwareUpdateRequiredDetails struct {
	OSVersion string `json:"OSVersion"`
}

// MDMAppleSoftwareUpdateRequired is the [error response][1] specified by Apple to indicate that the device
// needs to perform a software update before enrollment and setup can proceed.
//
// [1]: https://developer.apple.com/documentation/devicemanagement/errorcodesoftwareupdaterequired
type MDMAppleSoftwareUpdateRequired struct {
	Code    string                                `json:"code"` // "com.apple.softwareupdate.required"
	Details MDMAppleSoftwareUpdateRequiredDetails `json:"details"`
}

func NewMDMAppleSoftwareUpdateRequired(osVersion string) *MDMAppleSoftwareUpdateRequired {
	return &MDMAppleSoftwareUpdateRequired{
		Code:    MDMAppleSoftwareUpdateRequiredCode,
		Details: MDMAppleSoftwareUpdateRequiredDetails{OSVersion: osVersion},
	}
}

type MDMManagedCertificate struct {
	ProfileUUID          string            `db:"profile_uuid"`
	HostUUID             string            `db:"host_uuid"`
	ChallengeRetrievedAt *time.Time        `db:"challenge_retrieved_at"`
	NotValidBefore       *time.Time        `db:"not_valid_before"`
	NotValidAfter        *time.Time        `db:"not_valid_after"`
	Type                 CAConfigAssetType `db:"type"`
	CAName               string            `db:"ca_name"`
	Serial               *string           `db:"serial"`
	UpdatedAt            time.Time         `db:"updated_at"`
}

func (m MDMManagedCertificate) Equal(other MDMManagedCertificate) bool {
	challengeEqual := m.ChallengeRetrievedAt == nil && other.ChallengeRetrievedAt == nil ||
		m.ChallengeRetrievedAt != nil && other.ChallengeRetrievedAt != nil && m.ChallengeRetrievedAt.Equal(*other.ChallengeRetrievedAt)
	validBeforeEqual := m.NotValidBefore == nil && other.NotValidBefore == nil ||
		m.NotValidBefore != nil && other.NotValidBefore != nil && m.NotValidBefore.Equal(*other.NotValidBefore)
	validAfterEqual := m.NotValidAfter == nil && other.NotValidAfter == nil ||
		m.NotValidAfter != nil && other.NotValidAfter != nil && m.NotValidAfter.Equal(*other.NotValidAfter)
	serialEqual := m.Serial == nil && other.Serial == nil ||
		m.Serial != nil && other.Serial != nil && *m.Serial == *other.Serial
	return m.ProfileUUID == other.ProfileUUID &&
		m.HostUUID == other.HostUUID &&
		challengeEqual &&
		validBeforeEqual &&
		validAfterEqual &&
		m.Type == other.Type &&
		m.CAName == other.CAName &&
		serialEqual
}

// MDMAppleEnrolledDeviceInfo represents the information of a device enrolled
// in Apple MDM. Used by the MDM flow to re-create an iDevice that has been
// deleted from the hosts table but is still MDM-enrolled.
type MDMAppleEnrolledDeviceInfo struct {
	ID           string `db:"id"`
	SerialNumber string `db:"serial_number"`
	Authenticate string `db:"authenticate"`
	Platform     string `db:"platform"`
	EnrollTeamID *uint  `db:"enroll_team_id"`
}

type AppleMDMVPPInstaller interface {
	// CheckCanInstallVPPApps returns an error if the host can't be a target for VPP apps
	CheckCanInstallVPPApps(ctx context.Context, appleDevice bool, host *Host) error

	// InstallVPPAppPostValidation installs a VPP app using the token the app is bound to, assuming that
	// CheckCanInstallVPPApps has passed.
	// Returns the command UUID of the installation.
	InstallVPPAppPostValidation(ctx context.Context, host *Host, vppApp *VPPApp, opts HostSoftwareInstallOptions) (string, error)
}

const (
	DeviceLocationCmdName       = "DeviceLocation"
	EnableLostModeCmdName       = "EnableLostMode"
	DisableLostModeCmdName      = "DisableLostMode"
	SetRecoveryLockCmdName      = "SetRecoveryLock"
	VerifyRecoveryLockCmdName   = "VerifyRecoveryLock"
	AccountConfigurationCmdName = "AccountConfiguration"
	SetAutoAdminPasswordCmdName = "SetAutoAdminPassword"
	RotateFileVaultKeyCmdName   = "RotateFileVaultKey"
)

// CancelableAppleMDMRequestTypes are the request types of Apple MDM commands
// that can be canceled while they are still pending delivery to the device.
var CancelableAppleMDMRequestTypes = map[string]struct{}{
	"DeviceLock":          {},
	"EraseDevice":         {},
	"ClearPasscode":       {},
	EnableLostModeCmdName: {},
}

// PrimaryAccountType represents the type of the primary account for MacOS going through setup experience.
// Documented at https://developer.apple.com/documentation/devicemanagement/accountconfigurationcommand/command-data.dictionary
// if `SetPrimarySetupAccountAsRegularUser` or `SkipPrimarySetupAccountCreation` is true, you must configure a local admin account.
type PrimaryAccountType string

const (
	// The end user account will be created as an admin
	PrimaryAccountTypeAdmin PrimaryAccountType = "admin"
	// The end user account will be created as a standard user, but requires a local admin account to be configured.
	PrimaryAccountTypeStandard PrimaryAccountType = "standard"
	// The screen to setup a primary account will be skipped, and a local admin account must be configured.
	PrimaryAccountTypeNone PrimaryAccountType = "none"
)

func IsValidPrimaryAccountType(accountType string) bool {
	switch PrimaryAccountType(accountType) {
	case PrimaryAccountTypeAdmin, PrimaryAccountTypeStandard, PrimaryAccountTypeNone:
		return true
	default:
		return false
	}
}

func (t PrimaryAccountType) RequiresLocalAdminAccount() bool {
	return t == PrimaryAccountTypeStandard || t == PrimaryAccountTypeNone
}

type HostLocationData struct {
	HostID    uint    `db:"host_id"`
	Latitude  float64 `db:"latitude"`
	Longitude float64 `db:"longitude"`
}

// HostRecoveryLockPassword represents a recovery lock password for a host.
type HostRecoveryLockPassword struct {
	Password     *string
	Status       *MDMDeliveryStatus
	UpdatedAt    time.Time
	AutoRotateAt *time.Time // When auto-rotation is scheduled (1 hour after password is viewed)
}

// HostRecoveryLockPasswordPayload contains the data needed to store a recovery lock password.
type HostRecoveryLockPasswordPayload struct {
	HostUUID              string
	Password              string
	PendingSetCommandUUID string
}

type HostRecoveryLockPending struct {
	HasCurrentPassword bool `db:"has_current_password"` // Whether or not encrypted_password contains a value
	// SetsNewPassword is true when the pending install delivers a new password outside a rotation: a first set,
	// or a set after re-enrollment, which keeps the last known password as current.
	SetsNewPassword          bool             `db:"sets_new_password"`
	PendingSetCommandUUID    *string          `db:"pending_set_command_uuid"`
	PendingVerifyCommandUUID *string          `db:"pending_verify_command_uuid"`
	OperationType            MDMOperationType `db:"operation_type"`
	Retries                  int              `db:"retry"`
}

// HostRecoveryLockVerifyClaim is a host claimed to have its recovery lock verify sent.
type HostRecoveryLockVerifyClaim struct {
	HostUUID          string           `db:"host_uuid"`
	OperationType     MDMOperationType `db:"operation_type"`
	VerifyCommandUUID string           `db:"-"`
}

// HostRecoveryLockRotationStatus represents the current rotation state for a host's recovery lock.
type HostRecoveryLockRotationStatus struct {
	HostUUID           string  // Host UUID
	HasPassword        bool    // encrypted_password is not null and deleted=0
	Status             *string // current status (verified, failed, pending, NULL)
	OperationType      string  // install or remove
	HasPendingRotation bool    // pending_encrypted_password is not null
}

// HostAutoRotationInfo contains the minimal host data needed for auto-rotation activity logging.
type HostAutoRotationInfo struct {
	HostUUID    string `db:"host_uuid"`
	HostID      uint   `db:"host_id"`
	DisplayName string `db:"display_name"`
}

// HostManagedLocalAccountAutoRotationInfo carries the per-host data the rotation cron
// needs to enqueue a SetAutoAdminPassword command and decide whether to log the activity.
// InitiatedByFleet=false means a manual rotation was deferred (UUID was missing at click
// time) and the activity has already been logged by the service layer.
type HostManagedLocalAccountAutoRotationInfo struct {
	HostUUID         string `db:"host_uuid"`
	HostID           uint   `db:"host_id"`
	DisplayName      string `db:"display_name"`
	AccountUUID      string `db:"account_uuid"`
	InitiatedByFleet bool   `db:"initiated_by_fleet"`
}

type ADUEEnrollmentChallenge struct {
	ID             uint       `db:"id"`
	IdPAccountUUID string     `db:"idp_account_uuid"`
	ABMTokenID     *uint      `db:"abm_token_id"`
	ExpiresAt      time.Time  `db:"expires_at"`
	UsedAt         *time.Time `db:"used_at"`
}

// MDMAppleDEPEnrollmentChallenge is a one-time token that lets the device that
// completed end user authentication during automatic enrollment (ADE) download
// its enrollment profile.
type MDMAppleDEPEnrollmentChallenge struct {
	ID             uint       `db:"id"`
	IdPAccountUUID string     `db:"idp_account_uuid"`
	HardwareSerial string     `db:"hardware_serial"`
	HostUUID       string     `db:"host_uuid"`
	ExpiresAt      time.Time  `db:"expires_at"`
	UsedAt         *time.Time `db:"used_at"`
}

// DDMAsset is the JSON representation of an asset, only excluding the raw json.
type DDMAsset struct {
	AssetUUID  string     `db:"asset_uuid" json:"asset_uuid"`
	Name       string     `db:"name" json:"name"`
	Identifier string     `db:"identifier" json:"identifier"`
	CreatedAt  time.Time  `db:"created_at" json:"created_at"`
	UploadedAt *time.Time `db:"uploaded_at" json:"uploaded_at"`
	Checksum   []byte     `db:"token" json:"checksum"`
	TeamID     *uint      `db:"team_id" json:"-"` // Retrieve team ID for logic, but do not return it in JSON.
}

// DownloadableDDMAsset is a service struct that contains the DDMAsset for logic checks, and the raw JSON for serving back to the caller.
type DownloadableDDMAsset struct {
	DDMAsset
	Data []byte `db:"raw_json" json:"-"`
}

// MDMAppleDDMAssetBatchPayload is a single asset in a batch-set assets request,
// as received from the client (e.g. GitOps): the file name and its raw JSON
// contents.
type MDMAppleDDMAssetBatchPayload struct {
	Name     string `json:"name"`
	Contents []byte `json:"contents"`
}

// MDMAppleDDMAssetToSet is a fully-validated asset to upsert as part of a batch
// set. The service resolves Identifier and Type from the asset contents before
// handing it to the datastore.
type MDMAppleDDMAssetToSet struct {
	Name       string
	Identifier string
	Type       string
	Data       []byte
}

// MDMAppleDDMAssetsBatchChanges reports which assets a BatchSetAppleDDMAssets
// call created, edited, or deleted, so the caller can log the corresponding
// activities. Each slice holds asset names.
type MDMAppleDDMAssetsBatchChanges struct {
	Created []string
	Edited  []string
	Deleted []string
}

type RawDDMAsset struct {
	Type       string             `json:"Type"`
	Identifier string             `json:"Identifier"`
	Payload    RawDDMAssetPayload `json:"Payload"`
}

type RawDDMAssetPayload struct {
	Reference      RawDDMAssetPayloadReference `json:"Reference"`
	Authentication json.RawMessage             `json:"Authentication"` // We don't care about the inner, we use it for checking existence
}

// Struct describing the AssetData reference payload structure
// https://developer.apple.com/documentation/devicemanagement/assetdatareferenceobject (asset data is used as an example here)
type RawDDMAssetPayloadReference struct {
	ContentType string `json:"ContentType,omitempty"`
	DataURL     string `json:"DataURL"`
	HashSHA256  string `json:"Hash-SHA-256,omitempty"`
	Size        int64  `json:"Size,omitempty"`
}

// DDMAssetAuthz is used to check user authorization to read/write an
// DDM asset.
type DDMAssetAuthz struct {
	TeamID *uint `json:"team_id" renameto:"fleet_id"` // required for authorization by team
}

// AuthzType implements authz.AuthzTyper.
func (d DDMAssetAuthz) AuthzType() string {
	return "ddm_asset"
}

type ABReleaseDeviceStatus string

const (
	ABReleaseDeviceStatusSuccess ABReleaseDeviceStatus = "success"
	ABReleaseDeviceStatusError   ABReleaseDeviceStatus = "failed"
)

type ABReleaseDeviceResponse struct {
	HostID uint   `json:"host_id"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

// ABReleaseDeviceAuthz is used to check user authorization to release a device from AB.
type ABReleaseDeviceAuthz struct {
	TeamID *uint `json:"team_id,omitempty,omitzero"` // nolint:apiparamcheck // used for rego policy, and we only support team_id there.
}

func (a ABReleaseDeviceAuthz) AuthzType() string {
	return "mdm_ab_release"
}

// OSUpdateAsset represents the metadata for an asset in the Apple Software Lookup Service[1][2].
// Example:
//
//	{
//	    "ProductVersion": "14.6.1",
//	    "Build": "23G93",
//	    "PostingDate": "2024-08-07",
//	    "ExpirationDate": "2024-11-11",
//	    "SupportedDevices": [
//	        "J132AP",
//	        "VMA2MACOSAP",
//	        "VMM-x86_64"
//	    ]
//	}
//
// [1]: http://gdmf.apple.com/v2/pmv
// [2]:
// https://support.apple.com/guide/deployment/use-mdm-to-deploy-software-updates-depafd2fad80/web
type OSUpdateAsset struct {
	ProductVersion   string   `json:"ProductVersion"`
	Build            string   `json:"Build"`
	PostingDate      string   `json:"PostingDate"`
	ExpirationDate   string   `json:"ExpirationDate"`
	SupportedDevices []string `json:"SupportedDevices"`
}

type AppleSoftwareUpdateAsset struct {
	ProductVersion   string      `db:"product_version"`
	Build            string      `db:"build"`
	PostingDate      time.Time   `db:"posting_date"`
	ExpirationDate   time.Time   `db:"expiration_date"`
	SupportedDevices SliceString `db:"supported_devices"`
	FirstSeenAt      time.Time   `db:"first_seen_at"`
	UpdatedAt        time.Time   `db:"updated_at"`
}

type AppleSoftwareUpdateHost struct {
	HostUUID               string     `db:"host_uuid"`
	SoftwareUpdateDeviceID string     `db:"software_update_device_id"`
	TargetOSVersion        string     `db:"target_os_version"`
	TargetDeadline         *time.Time `db:"target_deadline"`
	ResolvedAt             *time.Time `db:"resolved_at"`
	TeamID                 uint       `db:"team_id"`
	Platform               string     `db:"platform"`
}

type ComputedAppleSoftwareUpdateHost struct {
	AppleSoftwareUpdateHost
	Resend bool
}

// MDMAppleAPNsSweepState is the APNs sweep cron's persisted position: the
// keyset cursor of the enrollment walk plus the batch size computed at the
// start of the pass, so the size rides along with the cursor instead of
// being recounted every tick. A nil state means no pass is in progress.
type MDMAppleAPNsSweepState struct {
	Cursor    string `json:"cursor"`
	BatchSize int    `json:"batch_size"`
}

// MDMAppleCommandCleanupCursor is a keyset position in a nano_command_results
// scan ordered by (updated_at, id, command_uuid): the order the
// (status, updated_at) index yields once InnoDB appends the primary key.
type MDMAppleCommandCleanupCursor struct {
	UpdatedAt   time.Time `json:"updated_at"`
	ID          string    `json:"id"`
	CommandUUID string    `json:"command_uuid"`
}

// MDMAppleCommandOrphanCursor is a keyset position in a nano_commands scan
// ordered by (created_at, command_uuid).
type MDMAppleCommandOrphanCursor struct {
	CreatedAt   time.Time `json:"created_at"`
	CommandUUID string    `json:"command_uuid"`
}

// MDMAppleCommandCleanupState is the Apple MDM command cleanup cron's persisted
// position between runs. Each retention scan keeps its own cursor so rows
// pinned at the front of one scan (never-swept types, guarded references)
// cannot starve the eligible rows behind them; a scan that reaches rows
// younger than its window resets its cursor and laps again. A nil state means
// every scan starts from the oldest rows.
type MDMAppleCommandCleanupState struct {
	// Retention is keyed by "<tier>:<status>", e.g. "short:Acknowledged". It
	// may be nil after a round trip through storage; a missing key means that
	// scan starts from the oldest rows.
	Retention map[string]MDMAppleCommandCleanupCursor `json:"retention"`
	Orphan    MDMAppleCommandOrphanCursor             `json:"orphan"`
}

// MDMAppleCommandCleanupStateStore persists the Apple MDM command cleanup
// cron's cursors between runs. Only the Redis-backed datastore implements it;
// like EnrollHostLimiter it is handed to the cron on its own rather than
// through Datastore, so deployments without it simply pass nil and every run
// starts from the oldest rows.
type MDMAppleCommandCleanupStateStore interface {
	// GetMDMAppleCommandCleanupState returns the stored cursors, or nil when
	// none are stored.
	GetMDMAppleCommandCleanupState(ctx context.Context) (*MDMAppleCommandCleanupState, error)
	// SetMDMAppleCommandCleanupState stores the cursors. A nil state resets
	// them.
	SetMDMAppleCommandCleanupState(ctx context.Context, state *MDMAppleCommandCleanupState) error
}

// MDMAppleCommandCleanupOptions carries the server config knobs into one run of
// the Apple MDM command cleanup.
type MDMAppleCommandCleanupOptions struct {
	// ShortRetention is how long inactive queue rows and completed commands
	// in AppleMDMShortRetentionClasses are kept; zero skips the inactive
	// purge and moves the short classes to the standard window.
	ShortRetention time.Duration
	// StandardRetention is how long other completed commands in
	// AppleMDMStandardRetentionRequestTypes are kept; zero skips that sweep.
	StandardRetention time.Duration
	// MaxRowDeletions caps queue/result pairs deleted per run; zero deletes
	// none.
	MaxRowDeletions int
	// MaxCmdDeletions caps nano_commands rows deleted per run; zero deletes
	// none.
	MaxCmdDeletions int
}

// MDMAppleCommandCleanupStats reports what one cleanup run did, for the cron's
// log line.
type MDMAppleCommandCleanupStats struct {
	InactivePairsDeleted int
	ShortPairsDeleted    int
	StandardPairsDeleted int
	// CommandsDeleted: nano_commands rows removed right after their pairs; OrphanCommandsDeleted: found by the background walk.
	CommandsDeleted       int
	OrphanCommandsDeleted int
	// RowBudgetExhausted is set when a pair sweep stopped early, on
	// MaxRowDeletions or its per-run scan cap, with candidates left, so the
	// backlog carries over to the next run.
	RowBudgetExhausted bool
	// CmdBudgetExhausted is set when the command mop stopped on
	// MaxCmdDeletions with candidates left.
	CmdBudgetExhausted bool
}

// The following constants represent which GetToken[1] service types supported by Fleet for Apple MDM.
//
// [1] https://developer.apple.com/documentation/devicemanagement/get-token#Discussion
const (
	TokenServiceTypeMAID = "com.apple.maid" // nolint:gosec // not a credential
)

const (
	TokenSourceDefault       = "default"
	TokenSourceDEPAssignment = "dep_assignment"
)

type AppleMDMCertPurpose string

const (
	AppleMDMCertPurposeADE         AppleMDMCertPurpose = "ade"
	AppleMDMCertPurposeOTAPhaseOne AppleMDMCertPurpose = "ota_phase1"
	AppleMDMCertPurposeOTAPhaseTwo AppleMDMCertPurpose = "ota_phase2"
	AppleMDMCertPurposeADUE        AppleMDMCertPurpose = "adue"
	AppleMDMCertPurposeSCEPRenewal AppleMDMCertPurpose = "renewal"
	AppleMDMCertPurposeACME        AppleMDMCertPurpose = "acme"
	AppleMDMCertPurposeACMERenewal AppleMDMCertPurpose = "acme_renewal"
)

// AppleSCEPEnrollmentChallengeTTL is how long a challenge handed out in an enrollment profile is valid. Devices
// use it right after receiving the profile.
const AppleSCEPEnrollmentChallengeTTL = time.Hour

// AppleSCEPRenewalChallengeTTL is how long a renewal challenge is valid. Devices can defer a renewal command
// (NotNow), and every re-delivery returns the same challenge until it's consumed or expires.
const AppleSCEPRenewalChallengeTTL = 30 * 24 * time.Hour

type AppleSCEPChallengeInfo struct {
	Purpose        AppleMDMCertPurpose `db:"purpose"`
	UUID           *string             `db:"host_uuid"`
	Serial         *string             `db:"hardware_serial"`
	IDPAccountUUID *string             `db:"idp_account_uuid"`
}

// BootstrapPackageDuringMigrationEnvEnabled reports whether FLEET_ALLOW_BOOTSTRAP_PACKAGE_DURING_MIGRATION
// forces the bootstrap package to be installed during MDM migrations, regardless of the
// macos_enable_bootstrap_package_during_migration setting.
func BootstrapPackageDuringMigrationEnvEnabled() bool {
	v := os.Getenv("FLEET_ALLOW_BOOTSTRAP_PACKAGE_DURING_MIGRATION")
	return v == "1" || strings.EqualFold(v, "true")
}
