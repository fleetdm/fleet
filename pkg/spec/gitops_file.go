package spec

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"

	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/server/fleet"
)

// GitOpsFile is the shape of a GitOps YAML file (default.yml, fleets/*.yml, unassigned.yml)
// with every key typed. Fleet's own structs are reused where they're already typed all the
// way down. Where they hold `any` or json.RawMessage, or where a field needs a gitops tag,
// a GitOpsFile* type shadows that field with the same json name.
//
// Rules that Fleet's structs don't express are written as a `gitops` struct tag. A tag is a
// comma-separated list of:
//
//	path               the value can be {path: file.yml} instead of inline content
//	paths              each item can also be {paths: "glob"}, implies path
//	file               the value is a file path, relative to the YAML file it's written in
//	keep=always        kept unchanged when omitted, null, or empty
//	keep=unless_empty  kept unchanged when omitted or null, cleared when set to an empty value
//	keep=on_omit       kept unchanged when omitted, cleared when set to null or empty
//	require=a+b|c      each item must set all the keys of at least one `|` group
//	strict=a+b         these keys of each item must be strings, never null or another type
type GitOpsFile struct {
	Name             string                   `json:"name,omitempty"`
	OrgSettings      *GitOpsFileOrgSettings   `json:"org_settings,omitempty" gitops:"path"`
	Settings         *GitOpsFileFleetSettings `json:"settings,omitempty" gitops:"path"`
	AgentOptions     *GitOpsFileAgentOptions  `json:"agent_options,omitempty" gitops:"path"`
	Controls         *GitOpsFileControls      `json:"controls,omitempty" gitops:"path"`
	Policies         []*GitOpsFilePolicy      `json:"policies,omitempty" gitops:"paths,require=name|path|paths,strict=name"`
	Reports          []*Query                 `json:"reports,omitempty" gitops:"paths,require=name+query|path|paths,strict=name+query"`
	Labels           []*GitOpsFileLabel       `json:"labels,omitempty" gitops:"paths,require=name|path|paths,strict=name"`
	Software         *GitOpsFileSoftware      `json:"software,omitempty"`
	CustomHostVitals []GitOpsCustomHostVital  `json:"custom_host_vitals,omitempty"`
}

// --- org_settings ---

type GitOpsFileOrgSettings struct {
	OrgInfo                   GitOpsFileOrgInfo                    `json:"org_info"`
	ServerSettings            fleet.ServerSettings                 `json:"server_settings"`
	SMTPSettings              *fleet.SMTPSettings                  `json:"smtp_settings,omitempty"`
	HostExpirySettings        fleet.HostExpirySettings             `json:"host_expiry_settings" gitops:"keep=unless_empty"`
	ActivityExpirySettings    fleet.ActivityExpirySettings         `json:"activity_expiry_settings"`
	Features                  GitOpsFileFeatures                   `json:"features"`
	SSOSettings               *fleet.SSOSettings                   `json:"sso_settings,omitempty"`
	FleetDesktop              fleet.FleetDesktopSettings           `json:"fleet_desktop"`
	VulnerabilitySettings     fleet.VulnerabilitySettings          `json:"vulnerability_settings"`
	WebhookSettings           fleet.WebhookSettings                `json:"webhook_settings"`
	Integrations              GitOpsFileIntegrations               `json:"integrations"`
	MDM                       GitOpsFileMDM                        `json:"mdm"`
	GitOpsConfig              fleet.GitOpsConfig                   `json:"gitops" gitops:"keep=always"`
	YaraRules                 []fleet.YaraRule                     `json:"yara_rules,omitempty" gitops:"require=path"`
	ConditionalAccess         *fleet.ConditionalAccessSettings     `json:"conditional_access,omitempty"`
	Secrets                   []GitOpsFileEnrollSecret             `json:"secrets"`
	CertificateAuthorities    *fleet.GroupedCertificateAuthorities `json:"certificate_authorities"`
	MicrosoftGraphCredentials []fleet.MicrosoftGraphCredential     `json:"microsoft_graph_credentials"`
}

type GitOpsFileOrgInfo struct {
	fleet.OrgInfo
	OrgLogoPathDarkMode  string `json:"org_logo_path_dark_mode,omitempty" gitops:"file"`
	OrgLogoPathLightMode string `json:"org_logo_path_light_mode,omitempty" gitops:"file"`
}

// GitOpsFileFeatures shadows additional_queries, which fleet.Features keeps as raw JSON.
type GitOpsFileFeatures struct {
	fleet.Features
	AdditionalQueries map[string]string `json:"additional_queries,omitempty"`
}

// GitOpsFileIntegrations shadows the Google integrations so their api_key_json can be tagged.
type GitOpsFileIntegrations struct {
	fleet.Integrations
	GoogleCalendar  []*GitOpsFileGoogleIntegration `json:"google_calendar"`
	GoogleWorkspace []*GitOpsFileGoogleIntegration `json:"google_workspace,omitempty"`
}

type GitOpsFileGoogleIntegration struct {
	Domain               string            `json:"domain"`
	ImpersonatedUserMail string            `json:"impersonated_user_email,omitempty"`
	APIKeyJSON           map[string]string `json:"api_key_json" gitops:"keep=always"`
}

type GitOpsFileMDM struct {
	fleet.MDM
	EndUserLicenseAgreement string `json:"end_user_license_agreement,omitempty" gitops:"file"`
	WindowsEULA             string `json:"windows_eula,omitempty" gitops:"file"`
}

type GitOpsFileEnrollSecret struct {
	Secret string `json:"secret"`
}

// --- settings (fleet-level) ---

type GitOpsFileFleetSettings struct {
	Features           GitOpsFileFeatures        `json:"features"`
	HostExpirySettings fleet.HostExpirySettings  `json:"host_expiry_settings" gitops:"keep=unless_empty"`
	WebhookSettings    fleet.TeamWebhookSettings `json:"webhook_settings"`
	Integrations       fleet.TeamIntegrations    `json:"integrations"`
	Secrets            []GitOpsFileEnrollSecret  `json:"secrets"`
}

// --- agent_options ---

type GitOpsFileAgentOptions struct {
	ScriptExecutionTimeout int                              `json:"script_execution_timeout,omitempty"`
	Config                 *GitOpsFileOsqueryConfig         `json:"config"`
	Overrides              *GitOpsFileAgentOptionsOverrides `json:"overrides,omitempty"`
	CommandLineFlags       map[string]GitOpsFileScalar      `json:"command_line_flags,omitempty"`
	Extensions             map[string]GitOpsFileExtension   `json:"extensions,omitempty"`
	UpdateChannels         *fleet.OrbitUpdateChannels       `json:"update_channels,omitempty"`
}

type GitOpsFileAgentOptionsOverrides struct {
	Platforms map[string]GitOpsFileOsqueryConfig `json:"platforms,omitempty"`
}

// GitOpsFileOsqueryConfig is the osquery config Fleet sends to osqueryd. Its option names
// are osquery's own, so they're kept as a map of names to scalar values.
type GitOpsFileOsqueryConfig struct {
	Options    map[string]GitOpsFileScalar    `json:"options,omitempty"`
	Decorators *GitOpsFileOsqueryDecorators   `json:"decorators,omitempty"`
	Schedule   map[string]GitOpsFileScheduled `json:"schedule,omitempty"`
	Packs      map[string]string              `json:"packs,omitempty"`
	FilePaths  map[string][]string            `json:"file_paths,omitempty"`
	YARA       *GitOpsFileOsqueryYARA         `json:"yara,omitempty"`
}

type GitOpsFileOsqueryDecorators struct {
	Load     []string            `json:"load,omitempty"`
	Always   []string            `json:"always,omitempty"`
	Interval map[string][]string `json:"interval,omitempty"`
}

type GitOpsFileScheduled struct {
	Query    string `json:"query"`
	Interval int    `json:"interval"`
	Platform string `json:"platform,omitempty"`
	Snapshot bool   `json:"snapshot,omitempty"`
}

type GitOpsFileOsqueryYARA struct {
	Signatures     map[string][]string `json:"signatures,omitempty"`
	FilePaths      map[string][]string `json:"file_paths,omitempty"`
	SignatureURLs  []string            `json:"signature_urls,omitempty"`
	ExcludePaths   []string            `json:"exclude_paths,omitempty"`
	FilePathsQuery map[string][]string `json:"file_paths_query,omitempty"`
}

type GitOpsFileExtension struct {
	Channel  string `json:"channel"`
	Platform string `json:"platform"`
}

// GitOpsFileScalar is a single osquery option or flag value: a bool, a number, or a string.
type GitOpsFileScalar struct {
	Bool   *bool
	Number *float64
	String *string
}

func (s *GitOpsFileScalar) UnmarshalJSON(data []byte) error {
	var boolValue bool
	err := json.Unmarshal(data, &boolValue)
	if err == nil {
		s.Bool = &boolValue
		return nil
	}
	var numberValue float64
	err = json.Unmarshal(data, &numberValue)
	if err == nil {
		s.Number = &numberValue
		return nil
	}
	var stringValue string
	err = json.Unmarshal(data, &stringValue)
	if err == nil {
		s.String = &stringValue
		return nil
	}
	return errors.New("expected a bool, a number, or a string")
}

// --- controls ---

type GitOpsFileControls struct {
	AndroidEnabledAndConfigured bool   `json:"android_enabled_and_configured"`
	WindowsEnabledAndConfigured bool   `json:"windows_enabled_and_configured"`
	EnableDiskEncryption        bool   `json:"enable_disk_encryption"`
	EnableRecoveryLockPassword  bool   `json:"enable_recovery_lock_password"`
	WindowsRequireBitLockerPIN  bool   `json:"windows_require_bitlocker_pin"`
	NameTemplate                string `json:"name_template"`

	MacOSUpdates   *fleet.AppleOSUpdateSettings `json:"macos_updates"`
	IOSUpdates     *fleet.AppleOSUpdateSettings `json:"ios_updates"`
	IPadOSUpdates  *fleet.AppleOSUpdateSettings `json:"ipados_updates"`
	WindowsUpdates *fleet.WindowsUpdates        `json:"windows_updates"`

	MacOSSetup               *GitOpsFileSetupExperience      `json:"macos_setup" renameto:"setup_experience"`
	AppleAccountProvisioning *fleet.AppleAccountProvisioning `json:"apple_account_provisioning"`
	Scripts                  []fleet.BaseItem                `json:"scripts"`

	MacOSSettings   *GitOpsFileAppleSettings `json:"macos_settings" renameto:"apple_settings"`
	WindowsSettings *fleet.WindowsSettings   `json:"windows_settings"`
	AndroidSettings *fleet.AndroidSettings   `json:"android_settings"`
	LinuxSettings   *fleet.LinuxSettings     `json:"linux_settings"`

	AppleRequireHardwareAttestation  bool `json:"apple_require_hardware_attestation"`
	OnlyAllowAppleBusinessEnrollment bool `json:"only_allow_apple_business_enrollment"`
	EnableProfileValidation          bool `json:"enable_profile_validation"`

	MacOSMigration                 *fleet.MacOSMigration `json:"macos_migration"`
	WindowsMigrationEnabled        bool                  `json:"windows_migration_enabled"`
	EnableTurnOnWindowsMDMManually bool                  `json:"enable_turn_on_windows_mdm_manually"`
	WindowsEntraTenantIDs          []string              `json:"windows_entra_tenant_ids"`
	WindowsEntraClientIDs          []string              `json:"windows_entra_client_ids"`
}

// GitOpsFileSetupExperience shadows the fleet.MacOSSetup keys that hold a file path.
type GitOpsFileSetupExperience struct {
	fleet.MacOSSetup
	MacOSSetupAssistant optjson.String `json:"macos_setup_assistant" renameto:"apple_setup_assistant" gitops:"file"`
	Script              optjson.String `json:"script" renameto:"macos_script" gitops:"file"`
}

type GitOpsFileAppleSettings struct {
	fleet.MacOSSettings
	CustomSettings []GitOpsFileProfile `json:"custom_settings" renameto:"configuration_profiles"`
}

type GitOpsFileProfile struct {
	fleet.MDMProfileSpec
	Activation string `json:"activation,omitempty" gitops:"file"`
}

// --- policies, labels ---

type GitOpsFilePolicy struct {
	fleet.BaseItem
	GitOpsPolicySpec
	InstallSoftware optjson.BoolOr[*GitOpsFilePolicyInstallSoftware] `json:"install_software"`
}

type GitOpsFilePolicyInstallSoftware struct {
	PolicyInstallSoftware
	PackagePath string `json:"package_path" gitops:"file"`
}

type GitOpsFileLabel struct {
	fleet.BaseItem
	fleet.LabelSpec
	Hosts              []string                 `json:"hosts" gitops:"keep=on_omit"`
	HostVitalsCriteria *fleet.HostVitalCriteria `json:"criteria,omitempty"`
}

// --- software ---

type GitOpsFileSoftware struct {
	Packages              []*fleet.SoftwarePackageSpec `json:"packages" gitops:"path,require=url|hash_sha256|path,strict=url+hash_sha256"`
	AppStoreApps          []*fleet.TeamSpecAppStoreApp `json:"app_store_apps" gitops:"paths,require=app_store_id|path|paths,strict=app_store_id"`
	FleetMaintainedApps   []*fleet.MaintainedAppSpec   `json:"fleet_maintained_apps" gitops:"paths,require=slug|path|paths,strict=slug"`
	PatchDeadlineSettings *GitOpsPatchDeadlineSettings `json:"patch_deadline_settings" gitops:"require=days+time"`
}

// --- reading the tags ---

// GitOpsTag is a parsed `gitops` struct tag.
type GitOpsTag struct {
	Path bool
	// Paths implies Path.
	Paths bool
	File  bool
	Keep  string
	// Require holds the `|` groups, each a list of keys that must all be set.
	Require    [][]string
	StrictKeys []string
}

func ParseGitOpsTag(tag string) GitOpsTag {
	var parsedTag GitOpsTag
	for _, part := range strings.Split(tag, ",") {
		name, value, _ := strings.Cut(part, "=")
		switch name {
		case "path":
			parsedTag.Path = true
		case "paths":
			parsedTag.Path = true
			parsedTag.Paths = true
		case "file":
			parsedTag.File = true
		case "keep":
			parsedTag.Keep = value
		case "require":
			for _, group := range strings.Split(value, "|") {
				parsedTag.Require = append(parsedTag.Require, strings.Split(group, "+"))
			}
		case "strict":
			parsedTag.StrictKeys = strings.Split(value, "+")
		}
	}
	return parsedTag
}

// GitOpsChildType returns the type and tag of key inside a value of parentType, matching
// both the json name and the renameto name. Shallower fields win over embedded ones, the
// same way encoding/json picks between them. It returns nil for a key it doesn't know.
func GitOpsChildType(parentType reflect.Type, key string) (reflect.Type, GitOpsTag) {
	parentType = gitOpsValueType(parentType)
	if parentType == nil {
		return nil, GitOpsTag{}
	}

	if parentType.Kind() == reflect.Map {
		return gitOpsValueType(parentType.Elem()), GitOpsTag{}
	}
	if parentType.Kind() != reflect.Struct {
		return nil, GitOpsTag{}
	}

	var embeddedFields []reflect.StructField
	for index := range parentType.NumField() {
		field := parentType.Field(index)
		if field.Anonymous {
			embeddedFields = append(embeddedFields, field)
			continue
		}
		if !field.IsExported() {
			continue
		}

		jsonName, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		renamedName, _, _ := strings.Cut(field.Tag.Get("renameto"), ",")
		if key == jsonName || (renamedName != "" && key == renamedName) {
			return gitOpsValueType(field.Type), ParseGitOpsTag(field.Tag.Get("gitops"))
		}
	}

	for _, field := range embeddedFields {
		childType, childTag := GitOpsChildType(field.Type, key)
		if childType != nil {
			return childType, childTag
		}
	}
	return nil, GitOpsTag{}
}

// GitOpsItemType returns the type of each item in a list of listType, or nil.
func GitOpsItemType(listType reflect.Type) reflect.Type {
	listType = gitOpsValueType(listType)
	if listType == nil || (listType.Kind() != reflect.Slice && listType.Kind() != reflect.Array) {
		return nil
	}
	return gitOpsValueType(listType.Elem())
}

// gitOpsValueType strips pointers and the optjson wrappers, which marshal to their inner
// value, so the YAML shape lines up with the Go type.
func gitOpsValueType(valueType reflect.Type) reflect.Type {
	for valueType != nil && valueType.Kind() == reflect.Pointer {
		valueType = valueType.Elem()
	}
	if valueType == nil || valueType.Kind() != reflect.Struct || !strings.HasSuffix(valueType.PkgPath(), "pkg/optjson") {
		return valueType
	}

	valueField, hasValue := valueType.FieldByName("Value")
	if hasValue {
		return gitOpsValueType(valueField.Type)
	}
	otherField, hasOther := valueType.FieldByName("Other")
	if hasOther {
		return gitOpsValueType(otherField.Type)
	}
	return valueType
}
