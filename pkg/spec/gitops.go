package spec

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/pkg/removednames"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/fleetdm/fleet/v4/server/mdm/microsoft/syncml"
	"github.com/fleetdm/fleet/v4/server/mdm/msstore"
	"github.com/fleetdm/fleet/v4/server/platform/logging"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/ghodss/yaml"
	"github.com/hashicorp/go-multierror"
	"golang.org/x/text/unicode/norm"
)

const LabelAPIGlobalTeamName = "global"

// LabelChangesSummary carries extra context of the labels operations for a config.
type LabelChangesSummary struct {
	LabelsToUpdate  []string
	LabelsToAdd     []string
	LabelsToRemove  []LabelChange
	LabelsMovements []LabelMovement
}

// HasChanges returns true if there are any label additions, removals, updates, or movements.
func (s LabelChangesSummary) HasChanges() bool {
	return len(s.LabelsToAdd) > 0 || len(s.LabelsToRemove) > 0 || len(s.LabelsToUpdate) > 0 || len(s.LabelsMovements) > 0
}

func NewLabelChangesSummary(changes []LabelChange, moves []LabelMovement) LabelChangesSummary {
	r := LabelChangesSummary{
		LabelsMovements: moves,
	}

	lookUp := make(map[string]any)
	for _, m := range moves {
		lookUp[m.Name] = nil
	}

	for _, change := range changes {
		if _, ok := lookUp[change.Name]; ok {
			continue
		}
		switch change.Op {
		case "+":

			r.LabelsToAdd = append(r.LabelsToAdd, change.Name)
		case "-":
			r.LabelsToRemove = append(r.LabelsToRemove, change)
		case "=":
			r.LabelsToUpdate = append(r.LabelsToUpdate, change.Name)
		}
	}
	return r
}

// LabelMovement specifies a label movement, a label is moved if its name is removed from the global level and added
// to a fleet, or the reverse
type LabelMovement struct {
	FromTeamName string // Source team name
	FromTeamID   *uint  // Source team ID, so the server only sets aside that fleet's label
	ToTeamName   string // Dest. team name
	Name         string // The label name
}

// LabelChange used for keeping track of label operations
type LabelChange struct {
	Name     string // The label name, unique among the labels this team can see
	ID       uint   // The existing label's ID; zero for a label being added
	Op       string // What operation to perform on the label. +:add, -:remove, =:no-op
	TeamName string // The team this label belongs to.
	FileName string // The filename that contains the label change
}

type ParseTypeError struct {
	Filename string   // The name of the file being parsed
	Keys     []string // The complete path to the field
	Field    string   // The field we tried to assign to
	Type     string   // The type that we want to have
	Value    string   // The type of the value that we received
	err      error    // The original error
}

func (e *ParseTypeError) Error() string {
	var keyPath []string
	keyPath = append(keyPath, e.Keys...)
	if e.Field != "" {
		var clearFields []string
		fields := strings.Split(e.Field, ".")
	fieldcheck:
		for _, field := range fields {
			for _, r := range field {
				// Any field name that contains an upper case letter is probably an embedded struct,
				// remove it from the field path to reduce end user confusion
				if unicode.IsUpper(r) {
					continue fieldcheck
				}
			}
			clearFields = append(clearFields, field)
		}
		keyPath = append(keyPath, strings.Join(clearFields, "."))
	}
	return fmt.Sprintf("Couldn't edit \"%s\" at \"%s\", expected type %s but got %s", e.Filename, strings.Join(keyPath, "."), e.Type, e.Value)
}

func (e *ParseTypeError) Unwrap() error {
	return e.err
}

// ParseUnknownKeyError represents an unknown/misspelled key found in a GitOps YAML file.
type ParseUnknownKeyError struct {
	Filename   string
	Path       string // dot-separated path context, e.g. "controls.apple_settings"
	Field      string // the unknown field name
	Suggestion string // suggested correct key, if a close match exists
}

func (e *ParseUnknownKeyError) Error() string {
	key := e.Field
	if e.Path != "" {
		key = e.Path + "." + e.Field
	}
	var suffix string
	if e.Suggestion != "" {
		suffix = fmt.Sprintf("; did you mean %q?", e.Suggestion)
	}
	return fmt.Sprintf("unknown key %q in %q%s", key, e.Filename, suffix)
}

// ParseRemovedKeyError is a key that Fleet no longer accepts in GitOps YAML. Unlike ParseUnknownKeyError, it stays an
// error when unknown keys are allowed.
type ParseRemovedKeyError struct {
	Filename string
	Path     string // dot-separated path of the object holding the key, e.g. "controls.setup_experience"
	Field    string
}

func (e *ParseRemovedKeyError) Error() string {
	key := e.Field
	if e.Path != "" {
		key = e.Path + "." + e.Field
	}
	entry, ok := removednames.Find(removednames.KindYAMLKey, key, "")
	if !ok {
		// An unregistered key still gets the Fleet 5 wording; TestRemovedKeysRegistered catches the missing entry.
		entry = removednames.Entry{Kind: removednames.KindYAMLKey, Old: key}
	}
	return fmt.Sprintf("in %q: %s", e.Filename, entry.Message())
}

func MaybeParseTypeError(filename string, keysPath []string, err error) error {
	unmarshallErr := &json.UnmarshalTypeError{}
	if errors.As(err, &unmarshallErr) {
		return &ParseTypeError{
			Filename: filename,
			Keys:     keysPath,
			Field:    unmarshallErr.Field,
			Type:     unmarshallErr.Type.String(),
			Value:    unmarshallErr.Value,
			err:      err,
		}
	}

	return fmt.Errorf("failed to unmarshal file \"%s\" key \"%s\": %w", filename, strings.Join(keysPath, "."), err)
}

// YamlUnmarshal unmarshals YAML bytes into JSON and then into the output struct. We have to do this
// because the yaml package stringifys the JSON parsing error before returning it, so we can't
// extract field information to produce a helpful error for users.
func YamlUnmarshal(yamlBytes []byte, out any) error {
	jsonBytes, err := yaml.YAMLToJSON(yamlBytes)
	if err != nil {
		return fmt.Errorf("failed to unmarshal YAML to JSON: %w", err)
	}
	if err := json.Unmarshal(jsonBytes, out); err != nil {
		return fmt.Errorf("failed to unmarshal JSON bytes: %w", err)
	}

	return nil
}

// If you add a new key to this struct, ensure the Set() method below also checks for it
type GitOpsControls struct {
	fleet.BaseItem
	MacOSUpdates   any                     `json:"macos_updates"`
	IOSUpdates     any                     `json:"ios_updates"`
	IPadOSUpdates  any                     `json:"ipados_updates"`
	TvOSUpdates    any                     `json:"tvos_updates"`
	MacOSSettings  any                     `json:"apple_settings" removedkey:"macos_settings"`
	MacOSSetup     *fleet.GitOpsMacOSSetup `json:"setup_experience" removedkey:"macos_setup"`
	MacOSMigration any                     `json:"macos_migration"`

	AppleAccountProvisioning *fleet.AppleAccountProvisioning `json:"apple_account_provisioning"`

	WindowsUpdates                 any `json:"windows_updates"`
	WindowsSettings                any `json:"windows_settings"`
	WindowsEnabledAndConfigured    any `json:"windows_mdm_enabled" removedkey:"windows_enabled_and_configured"`
	WindowsMigrationEnabled        any `json:"windows_mdm_migration_enabled" removedkey:"windows_migration_enabled"`
	EnableTurnOnWindowsMDMManually any `json:"enable_turn_on_windows_mdm_manually"`
	WindowsEntraTenantIDs          any `json:"windows_entra_tenant_ids"`
	WindowsEntraClientIDs          any `json:"windows_entra_client_ids"`
	AndroidEnabledAndConfigured    any `json:"android_enabled_and_configured"`
	AndroidSettings                any `json:"android_settings"`
	LinuxSettings                  any `json:"linux_settings"`

	AppleRequireHardwareAttestation     any `json:"apple_require_hardware_attestation"`
	OnlyAllowAppleBusinessEnrollment    any `json:"only_allow_apple_business_enrollment"`
	OnlyAllowAndroidZeroTouchEnrollment any `json:"only_allow_android_zero_touch_enrollment"`
	EnableProfileValidation             any `json:"enable_profile_validation"`

	EnableDiskEncryption       any              `json:"enable_disk_encryption"`
	EnableRecoveryLockPassword any              `json:"macos_recovery_lock_password_enabled" removedkey:"enable_recovery_lock_password"`
	RequireBitLockerPIN        any              `json:"windows_require_bitlocker_pin,omitempty"`
	NameTemplate               any              `json:"name_template"`
	Scripts                    []fleet.BaseItem `json:"scripts"`

	Defined bool
}

func (c GitOpsControls) Set() bool {
	return c.MacOSUpdates != nil || c.IOSUpdates != nil ||
		c.IPadOSUpdates != nil || c.TvOSUpdates != nil || c.MacOSSettings != nil ||
		c.MacOSSetup != nil || c.MacOSMigration != nil ||
		c.WindowsUpdates != nil || c.WindowsSettings != nil || c.WindowsEnabledAndConfigured != nil ||
		c.WindowsMigrationEnabled != nil || c.EnableDiskEncryption != nil || c.EnableRecoveryLockPassword != nil ||
		len(c.Scripts) > 0 || c.AndroidEnabledAndConfigured != nil || c.AndroidSettings != nil ||
		c.AppleRequireHardwareAttestation != nil || c.EnableTurnOnWindowsMDMManually != nil ||
		c.WindowsEntraTenantIDs != nil || c.WindowsEntraClientIDs != nil || c.RequireBitLockerPIN != nil ||
		c.AppleAccountProvisioning != nil ||
		c.OnlyAllowAppleBusinessEnrollment != nil || c.OnlyAllowAndroidZeroTouchEnrollment != nil ||
		c.EnableProfileValidation != nil ||
		c.NameTemplate != nil || c.LinuxSettings != nil
}

type Policy struct {
	fleet.BaseItem
	GitOpsPolicySpec
}

type GitOpsPolicySpec struct {
	fleet.PolicySpec
	// Shadows PolicySpec.ContinuousAutomationsEnabled to tell whether the key was set
	// explicitly vs. omitted, which the patch option validation needs.
	ContinuousAutomations      optjson.Bool                           `json:"continuous_automations_enabled"`
	ForcePatchKey              optjson.Bool                           `json:"force_patch"`
	RunScript                  *PolicyRunScript                       `json:"run_script"`
	InstallSoftware            optjson.BoolOr[*PolicyInstallSoftware] `json:"install_software"`
	ResendConfigurationProfile string                                 `json:"resend_configuration_profile"`
	// InstallSoftwareURL is populated after parsing the software installer yaml
	// referenced by InstallSoftware.PackagePath.
	InstallSoftwareURL string `json:"-"`
	// RunScriptName is populated after confirming the script exists on both the file system
	// and in the controls scripts list for the same team
	RunScriptName *string `json:"-"`
}

type PolicyRunScript struct {
	Path string `json:"path"`
}

type PolicyInstallSoftware struct {
	PackagePath            string `json:"package_path"`
	AppStoreID             string `json:"app_store_id"`
	HashSHA256             string `json:"hash_sha256"`
	FleetMaintainedAppSlug string `json:"fleet_maintained_app_slug"`
}

type Query struct {
	fleet.BaseItem
	fleet.QuerySpec
}

type Label struct {
	fleet.BaseItem
	fleet.LabelSpec
}

// UnmarshalJSON distinguishes between "hosts" key omitted (nil, preserve
// existing membership) and "hosts" key present with null value (clear all
// hosts). Both cases produce a nil HostsSlice after default unmarshaling,
// so we check the raw JSON for the key's presence.
func (l *Label) UnmarshalJSON(data []byte) error {
	// Use an alias to prevent infinite recursion.
	type LabelAlias Label
	var alias LabelAlias
	if err := json.Unmarshal(data, &alias); err != nil {
		return err
	}
	*l = Label(alias)

	if l.Hosts == nil {
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(data, &raw); err == nil {
			if _, ok := raw["hosts"]; ok {
				// "hosts" key was explicitly set to null — clear all hosts.
				l.Hosts = []string{}
			}
		}
	}
	return nil
}

type SoftwarePackage struct {
	fleet.BaseItem
	fleet.SoftwarePackageSpec
}

func (spec SoftwarePackage) HydrateToPackageLevel(packageLevel fleet.SoftwarePackageSpec, ext string) (fleet.SoftwarePackageSpec, error) {
	isScript := fleet.IsScriptPackage(ext)

	// Script-only packages are configured inline in the team YAML, so their
	// uninstall/post-install scripts and pre-install query are allowed here;
	// other packages keep those in a package YAML. install_script, url, and hash
	// are never valid at the team level.
	if spec.InstallScript.Path != "" || spec.URL != "" || spec.SHA256 != "" ||
		(!isScript && (spec.UninstallScript.Path != "" || spec.PostInstallScript.Path != "" || spec.PreInstallQuery.Path != "")) {
		if isScript {
			return packageLevel, fmt.Errorf("the software package defined in %s must not have install_script, URL, or hash specified at the fleet level", *spec.Path)
		}
		return packageLevel, fmt.Errorf("the software package defined in %s must not have icons, scripts, queries, URL, or hash specified at the fleet level", *spec.Path)
	}

	// Icon should be allowed at the team level yaml for script packages which must be specified as a path
	if spec.Icon.Path != "" {
		if !fleet.IsScriptPackage(ext) {
			return packageLevel, fmt.Errorf("the software package defined in %s must not have icons, scripts, queries, URL, or hash specified at the fleet level", *spec.Path)
		}
	}

	// Inherit fleet-level fields onto any package that didn't set them, so a value
	// set once at the fleet level applies to every package of the title. Which level
	// a field may live at for a yaml file with multiple packages is validated separately.
	if !packageLevel.SelfService {
		packageLevel.SelfService = spec.SelfService
	}
	if len(packageLevel.Categories.Value) == 0 {
		packageLevel.Categories = spec.Categories
	}
	if len(packageLevel.LabelsIncludeAny) == 0 && len(packageLevel.LabelsExcludeAny) == 0 && len(packageLevel.LabelsIncludeAll) == 0 {
		packageLevel.LabelsIncludeAny = spec.LabelsIncludeAny
		packageLevel.LabelsExcludeAny = spec.LabelsExcludeAny
		packageLevel.LabelsIncludeAll = spec.LabelsIncludeAll
	}
	if !packageLevel.InstallDuringSetup.Valid {
		packageLevel.InstallDuringSetup = spec.InstallDuringSetup
	}
	if !packageLevel.SetupExperiencePlatform.Set {
		packageLevel.SetupExperiencePlatform = spec.SetupExperiencePlatform
	}
	if packageLevel.Configuration.Path == "" {
		packageLevel.Configuration = spec.Configuration
	}

	// This will only override display name set at path: path/to/software.yml level
	// if display_name is specified at the team level yml
	if spec.DisplayName != "" {
		packageLevel.DisplayName = spec.DisplayName
	}

	return packageLevel, nil
}

func validatePackageFieldPlacement(teamLevel SoftwarePackage, pkg *fleet.SoftwarePackageSpec, multiple bool) error {
	id := pkg.URL
	if id == "" {
		id = pkg.SHA256
	}
	if id == "" {
		id = pkg.ReferencedYamlPath
	}

	if (teamLevel.SelfService && pkg.SelfService) ||
		(len(teamLevel.Categories.Value) > 0 && len(pkg.Categories.Value) > 0) {
		return fmt.Errorf(fleet.SoftwareSelfServiceCategoriesConflictMessage, id)
	}
	if multiple && pkg.InstallDuringSetup.Valid {
		return fmt.Errorf(fleet.SoftwareSetupExperienceFleetLevelOnlyMessage, id)
	}
	// A single package may set labels at either level but not both. If multiple
	// packages are defined, labels are not allowed at the fleet level.
	teamLevelLabels := len(teamLevel.LabelsIncludeAny) > 0 || len(teamLevel.LabelsExcludeAny) > 0 || len(teamLevel.LabelsIncludeAll) > 0
	pkgLabels := len(pkg.LabelsIncludeAny) > 0 || len(pkg.LabelsExcludeAny) > 0 || len(pkg.LabelsIncludeAll) > 0
	if !multiple && teamLevelLabels && pkgLabels {
		return fmt.Errorf(fleet.SoftwareLabelsConflictMessage, id)
	}
	return nil
}

type Software struct {
	Packages            []SoftwarePackage    `json:"packages"`
	AppStoreApps        []AppStoreApp        `json:"app_store_apps"`
	FleetMaintainedApps []FleetMaintainedApp `json:"fleet_maintained_apps"`
	// PatchDeadlineSettings holds the values as YAML gave them, so the validator can tell a number from a string.
	PatchDeadlineSettings *PatchDeadlineSettingsSpec `json:"patch_deadline_settings"`
}

type PatchDeadlineSettingsSpec struct {
	Days any `json:"days"`
	Time any `json:"time"`
}

type AppStoreApp struct {
	fleet.BaseItem
	fleet.TeamSpecAppStoreApp
}

type FleetMaintainedApp struct {
	fleet.BaseItem
	fleet.MaintainedAppSpec
}

// GitOpsMDM extends fleet.MDM with gitops-only fields that are not part of the server type.
type GitOpsMDM struct {
	fleet.MDM
	EndUserLicenseAgreement any                                                      `json:"end_user_license_agreement,omitempty"`
	WindowsEULA             any                                                      `json:"windows_eula,omitempty"`
	VolumePurchasingProgram optjson.Slice[fleet.MDMAppleVolumePurchasingProgramInfo] `json:"volume_purchasing_program"`
}

// GitOpsOrgSettings defines the valid keys for the top-level `org_settings:` section.
// It embeds fleet.AppConfig for all standard settings and adds gitops-only keys
// that are extracted before the config is sent to the server API.
type GitOpsOrgSettings struct {
	fleet.AppConfig
	Secrets                any `json:"secrets"`
	CertificateAuthorities any `json:"certificate_authorities"`
	// MicrosoftGraphCredentials are the outbound Entra app-registration credentials Fleet authenticates with when
	// reading Windows Autopilot devices, as opposed to the inbound enrollment allowlists under controls. It sits here
	// rather than under controls to match every other credential in GitOps: it is applied through its own endpoint,
	// exactly like certificate_authorities above.
	MicrosoftGraphCredentials any `json:"microsoft_graph_credentials"`
	// YaraRules lists each YARA rule file by path. It shadows fleet.AppConfig.YaraRules,
	// whose name and contents are filled in from that file.
	YaraRules []fleet.YaraRuleSpec `json:"yara_rules"`
}

// GitOpsOrgInfo extends fleet.OrgInfo with gitops-only path keys for uploading
// a custom org logo from a local file. The path keys are extracted from the
// OrgInfo before it's sent to the AppConfig PATCH endpoint, and the actual
// PUT /api/v1/fleet/logo upload runs after the PATCH succeeds (see
// Client.DoGitOps in server/service/client.go) so a PATCH failure leaves
// logo storage untouched.
type GitOpsOrgInfo struct {
	fleet.OrgInfo
	OrgLogoPathDarkMode  string `json:"org_logo_path_dark_mode,omitempty"`
	OrgLogoPathLightMode string `json:"org_logo_path_light_mode,omitempty"`
}

// GitOpsFleetSettings defines the valid keys for the top-level `settings:` section (fleet-level).
// It embeds fleet.TeamConfig for all standard settings and adds gitops-only keys
// that are extracted before the config is sent to the server API.
type GitOpsFleetSettings struct {
	fleet.TeamConfig
	Secrets any `json:"secrets"`
}

type GitOps struct {
	TeamID       *uint
	TeamName     *string
	TeamSettings map[string]interface{}
	OrgSettings  map[string]interface{}
	AgentOptions *json.RawMessage
	Controls     GitOpsControls
	Policies     []*GitOpsPolicySpec
	Queries      []*fleet.QuerySpec

	Labels              []*fleet.LabelSpec
	LabelChangesSummary LabelChangesSummary

	// CustomHostVitals are the custom host vital definitions (names only; per-host
	// values are never set via GitOps). Global-only: cannot be set on a team/fleet file.
	CustomHostVitals []fleet.CustomHostVital

	// Software is only allowed on teams, not on global config.
	Software GitOpsSoftware
	// FleetSecrets is a map of secret names to their values, extracted from FLEET_SECRET_ environment variables used in profiles and scripts.
	FleetSecrets map[string]string

	// LabelsPresent indicates that the `labels:` key was explicitly present in the YAML file.
	LabelsPresent bool
	// SoftwarePresent indicates that the `software:` key was explicitly present in the YAML file.
	SoftwarePresent bool
	// SecretsPresent indicates that the `secrets:` key was explicitly present in the YAML file.
	SecretsPresent bool
	// CustomHostVitalsPresent indicates that the `custom_host_vitals:` key was explicitly present in the YAML file.
	CustomHostVitalsPresent bool

	resolver *pathResolver
}

// GitOpsCustomHostVital defines the valid keys for an item in the top-level
// `custom_host_vitals:` list. Definitions only (a name) -- per-host values are
// never set via GitOps.
type GitOpsCustomHostVital struct {
	Name string `json:"name"`
}

type GitOpsSoftware struct {
	Packages            []*fleet.SoftwarePackageSpec
	AppStoreApps        []*fleet.TeamSpecAppStoreApp
	FleetMaintainedApps []*fleet.MaintainedAppSpec
	// PatchDeadlineSettings is nil when the file omits the key.
	PatchDeadlineSettings *GitOpsPatchDeadlineSettings `json:"patch_deadline_settings"`
}

// GitOpsPatchDeadlineSettings has no fleet ID, since the fleet comes from the file.
type GitOpsPatchDeadlineSettings struct {
	Days []string `json:"days"`
	Time string   `json:"time"`
}

type Logf func(format string, a ...interface{})

// GitOpsOptions configures optional behavior for GitOps file parsing.
type GitOpsOptions struct {
	// AllowUnknownKeys causes unknown key errors to be logged as warnings
	// instead of returned as errors.
	AllowUnknownKeys bool
	// SyntheticSoftwareByTeam maps team names to JSON-encoded software specs
	// from the server. When the software: key is excepted from GitOps and
	// omitted from the YAML, this data is injected so that parseSoftware can
	// populate result.Software for policy validation (install_software and
	// patch policy references). SoftwarePresent remains false so that
	// downstream exception enforcement still works correctly.
	SyntheticSoftwareByTeam map[string]json.RawMessage
	// RootDir is the directory that file paths must stay inside, so a run only uses files from the repository. If empty,
	// file paths are refused.
	RootDir string
}

// GitOpsFromFile parses a GitOps yaml file.
func GitOpsFromFile(filePath, baseDir string, appConfig *fleet.EnrichedAppConfig, logFn Logf, opts ...GitOpsOptions) (*GitOps, error) {
	var options GitOpsOptions
	if len(opts) > 1 {
		panic("too many options provided to GitOpsFromFile")
	} else if len(opts) == 1 {
		options = opts[0]
	}
	b, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to read file: %s: %w", filePath, err)
	}

	// Replace $var and ${var} with env values.
	b, err = ExpandEnvBytes(b)
	if err != nil {
		return nil, fmt.Errorf("failed to expand environment in file %s: %w", filePath, err)
	}

	// First unmarshal to map[string]any for deprecation handling
	var rawData map[string]any
	if err := yaml.Unmarshal(b, &rawData); err != nil {
		return nil, fmt.Errorf("failed to unmarshal file %w: \n", err)
	}

	// Apply deprecated key mappings (e.g., queries -> reports), then reject the keys that Fleet 5 removed
	if err := ApplyDeprecatedKeyMappings(rawData, logFn); err != nil {
		return nil, fmt.Errorf("failed to process deprecated keys in file %s: %w", filePath, err)
	}
	if err := RejectRemovedKeys(rawData, filePath); err != nil {
		return nil, err
	}

	// Re-marshal and unmarshal to map[string]json.RawMessage for existing parsing logic
	updatedBytes, err := json.Marshal(rawData)
	if err != nil {
		return nil, fmt.Errorf("failed to re-marshal file %s: %w", filePath, err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(updatedBytes, &top); err != nil {
		return nil, fmt.Errorf("failed to unmarshal file %s: %w", filePath, err)
	}
	// This should never happen since we don't support empty yaml files,
	// but adding for defensive purposes.
	if top == nil {
		top = make(map[string]json.RawMessage)
	}

	var multiError *multierror.Error
	result := &GitOps{}
	result.FleetSecrets = make(map[string]string)

	if result.resolver, err = newPathResolver(options.RootDir, filePath); err != nil {
		return nil, err
	}

	topKeys := []string{"name", "settings", "org_settings", "agent_options", "controls", "policies", "reports", "software", "labels", "custom_host_vitals"}
	for k := range top {
		if !slices.Contains(topKeys, k) {
			multiError = multierror.Append(multiError, fmt.Errorf("unknown top-level field: %s", k))
		}
	}

	// The removed file name fails whatever the file contains.
	removedFile := filepath.Base(filePath) == "no-team.yml"
	if removedFile {
		multiError = multierror.Append(multiError, removedNameError(removednames.KindFileName, "no-team.yml"))
	}

	// Figure out if this is an org or fleet settings file
	teamRaw, teamOk := top["name"]
	settingsRaw, settingsOk := top["settings"]
	orgSettingsRaw, orgOk := top["org_settings"]
	switch {
	case orgOk:
		if teamOk || settingsOk {
			multiError = multierror.Append(multiError, errors.New("'org_settings' cannot be used with 'name', 'settings'"))
		} else {
			multiError = parseOrgSettings(orgSettingsRaw, result, baseDir, filePath, logFn, multiError)
		}
	case teamOk:
		multiError = parseName(teamRaw, result, filePath, multiError)
		// Report both removed names in one run.
		removedName := result.TeamName != nil && strings.EqualFold(*result.TeamName, fleet.ReservedNameNoTeam)
		if removedName {
			multiError = multierror.Append(multiError, removedNameError(removednames.KindYAMLValue, "name: No team"))
		}
		switch {
		case removedFile || removedName:
			return result, multiError.ErrorOrNil()
		case filepath.Base(filePath) == "unassigned.yml" && !result.IsUnassignedTeam():
			multiError = multierror.Append(multiError, errors.New("`name` must be `Unassigned` for `unassigned.yml`"))
			return result, multiError.ErrorOrNil()
		case result.IsUnassignedTeam() && filepath.Base(filePath) != "unassigned.yml":
			multiError = multierror.Append(multiError, fmt.Errorf("file `%s` for unassigned hosts must be named `unassigned.yml`", filePath))
			return result, multiError.ErrorOrNil()
		case result.IsUnassignedTeam():
			result.TeamName = new(unassignedTeamName)
			// For No Team, we allow settings but only process webhook_settings from it
			if settingsOk {
				multiError = parseNoTeamSettings(settingsRaw, result, filePath, multiError)
			}
		default:
			// Allow omitting settings key for teams, clearing all team settings as a result.
			if !settingsOk {
				settingsRaw = json.RawMessage("null")
			}
			multiError = parseTeamSettings(settingsRaw, result, baseDir, filePath, multiError)
		}
	default:
		switch filepath.Base(filePath) {
		case "no-team.yml":
			// Reported above.
		case "unassigned.yml":
			multiError = multierror.Append(multiError, errors.New("`name` must be `Unassigned` for `unassigned.yml`"))
		default:
			multiError = multierror.Append(multiError, fmt.Errorf("No `name` was provided in %s. If this file is intended to define org-level settings, add `org_settings:` as a top-level key. Otherwise, use `name` to specify the fleet name.", filePath))
		}
	}

	for _, topKey := range topKeys {
		// "name" is handled later with special logic based on the filename.
		// "labels" and "software" are special cases where omitting may be a no-op (based on
		// exception settings), rather than a directive to clear settings.
		// "custom_host_vitals" has no exception setting -- omitting it always means clear-all -- but still needs its own
		// presence tracking (parseCustomHostVitals below), so it's excluded from the generic
		// null-default handling too. settings keys were handled above.
		if topKey == "name" || topKey == "labels" || topKey == "software" || topKey == "custom_host_vitals" || topKey == "settings" || topKey == "org_settings" {
			continue
		}
		// "controls" can be set on _either_ global or "no team" file, and we can't say which it is if both
		// files aren't supplied, so play it safe and require it to be set on one or the other.
		if (result.IsNoTeam() || result.IsGlobal()) && topKey == "controls" {
			continue
		}
		// "agent_options" and "reports" are not supported in no-team/unassigned files.
		if result.IsNoTeam() && (topKey == "agent_options" || topKey == "reports") {
			continue
		}
		// Default top keys to null if not present.
		// This will clear the settings as if the key was provided with an empty value.
		if _, ok := top[topKey]; !ok {
			top[topKey] = json.RawMessage("null")
		}
	}

	// Get the labels. LabelsPresent tracks whether the key was in the YAML.
	if _, ok := top["labels"]; ok {
		result.LabelsPresent = true
		if result.IsNoTeam() {
			logFn("[!] 'labels' is not supported in %s. This key will be ignored.\n", filepath.Base(filePath))
		} else {
			multiError = parseLabels(top, result, baseDir, logFn, filePath, multiError)
		}
	}
	// Get the custom host vitals. CustomHostVitalsPresent tracks whether the key was in the YAML.
	if _, ok := top["custom_host_vitals"]; ok {
		result.CustomHostVitalsPresent = true
		multiError = parseCustomHostVitals(top, result, filePath, multiError)
	}
	// Get other top-level entities.
	multiError = parseControls(top, result, logFn, filePath, multiError)
	multiError = parseAgentOptions(top, result, baseDir, logFn, filePath, multiError)
	multiError = parseReports(top, result, baseDir, logFn, filePath, multiError)

	if appConfig != nil && appConfig.License.IsPremium() {
		multiError = parseSoftware(top, result, baseDir, logFn, filePath, options, multiError)
	}

	// Policies can reference software installers and scripts, thus we parse them after parseSoftware and parseControls.
	multiError = parsePolicies(top, result, baseDir, logFn, filePath, multiError)

	multiError = multierror.Append(multiError, confineApplyTimePaths(result, baseDir)...)

	// If AllowUnknownKeys is set, filter out ParseUnknownKeyError and log them as warnings.
	if options.AllowUnknownKeys {
		return result, filterWarnings(multiError, logFn, reflect.TypeFor[*ParseUnknownKeyError]())
	}

	return result, multiError.ErrorOrNil()
}

func parseName(raw json.RawMessage, result *GitOps, filePath string, multiError *multierror.Error) *multierror.Error {
	if err := json.Unmarshal(raw, &result.TeamName); err != nil {
		return multierror.Append(multiError, MaybeParseTypeError(filePath, []string{"name"}, err))
	}
	if result.TeamName != nil {
		*result.TeamName = strings.TrimSpace(*result.TeamName)
	}
	if result.TeamName == nil || *result.TeamName == "" {
		return multierror.Append(multiError, errors.New("fleet 'name' is required"))
	}
	if fleet.TeamNameKey(*result.TeamName) == "" {
		return multierror.Append(multiError, fmt.Errorf("fleet 'name' %s", fleet.TeamNameNoLetterOrNumberReason))
	}
	// Normalize team name for full Unicode support, so that we can assume team names are unique going forward
	normalized := norm.NFC.String(*result.TeamName)
	result.TeamName = &normalized
	return multiError
}

func (g *GitOps) global() bool {
	return g.TeamName == nil || *g.TeamName == ""
}

func (g *GitOps) IsGlobal() bool {
	return g.global()
}

func (g *GitOps) IsNoTeam() bool {
	return g.IsUnassignedTeam()
}

func (g *GitOps) IsUnassignedTeam() bool {
	return g.TeamName != nil && strings.EqualFold(*g.TeamName, unassignedTeamName)
}

func (g *GitOps) CoercedTeamName() string {
	if g.global() {
		return LabelAPIGlobalTeamName
	}
	return *g.TeamName
}

const unassignedTeamName = "Unassigned"

func parseOrgSettings(raw json.RawMessage, result *GitOps, baseDir string, filePath string, logFn Logf, multiError *multierror.Error) *multierror.Error {
	var orgSettingsTop fleet.BaseItem
	if err := json.Unmarshal(raw, &orgSettingsTop); err != nil {
		return multierror.Append(multiError, MaybeParseTypeError(filePath, []string{"org_settings"}, err))
	}
	noError := true
	settingsFilePath := filePath
	var resolvedPath string
	if orgSettingsTop.Path != nil {
		settingsFilePath = *orgSettingsTop.Path
		var err error
		if resolvedPath, err = result.resolver.resolve(baseDir, *orgSettingsTop.Path); err != nil {
			return multierror.Append(multiError, err)
		}
		fileBytes, err := os.ReadFile(resolvedPath)
		if err != nil {
			noError = false
			multiError = multierror.Append(multiError, fmt.Errorf("failed to read org settings file %s: %v", *orgSettingsTop.Path, err))
		} else {
			// Replace $var and ${var} with env values.
			fileBytes, err = ExpandEnvBytes(fileBytes)
			if err != nil {
				noError = false
				multiError = multierror.Append(
					multiError, fmt.Errorf("failed to expand environment in file %s: %v", *orgSettingsTop.Path, err),
				)
			} else {
				var pathOrgSettings fleet.BaseItem
				if err := YamlUnmarshal(fileBytes, &pathOrgSettings); err != nil {
					noError = false
					multiError = multierror.Append(
						multiError, MaybeParseTypeError(*orgSettingsTop.Path, []string{"org_settings"}, err),
					)
				} else {
					if pathOrgSettings.Path != nil {
						noError = false
						multiError = multierror.Append(
							multiError,
							fmt.Errorf("nested paths are not supported: %s in %s", *pathOrgSettings.Path, *orgSettingsTop.Path),
						)
					} else {
						raw = fileBytes
						var fileOrgSettings map[string]any
						if err := YamlUnmarshal(fileBytes, &fileOrgSettings); err == nil {
							if err := RejectRemovedKeys(map[string]any{"org_settings": fileOrgSettings}, *orgSettingsTop.Path); err != nil {
								noError = false
								multiError = multierror.Append(multiError, err)
							}
						}
					}
				}
			}
		}
	}
	if noError {
		if err := YamlUnmarshal(raw, &result.OrgSettings); err != nil {
			// This error is currently unreachable because we know the file is valid YAML when we checked for nested path
			multiError = multierror.Append(multiError, MaybeParseTypeError(filePath, []string{"org_settings"}, err))
		} else {
			// Anchor relative paths from a nested org_settings file to its own directory;
			// otherwise they'd later resolve against the main file's baseDir and fail.
			if orgSettingsTop.Path != nil {
				reanchorOrgSettingsPaths(result.OrgSettings, filepath.Dir(resolvedPath))
			}

			multiError = parseSecrets(result, multiError)
			multiError = validateOrgInfoLogo(result.OrgSettings, multiError)
			multiError = validateGitOpsConfig(result.OrgSettings, multiError)
			multiError = validateSSOConfig(result.OrgSettings, multiError)
			multiError = normalizeMDMSSOConfig(result.OrgSettings, multiError)
		}

		// Drop the removed scripts_disabled setting before the unknown-key check. Only warn when it's false.
		serverSettings, _ := result.OrgSettings["server_settings"].(map[string]any)
		for key, value := range serverSettings {
			if !strings.EqualFold(key, "scripts_disabled") {
				continue
			}
			removedKeyErr := &ParseRemovedKeyError{Filename: settingsFilePath, Path: "org_settings.server_settings", Field: "scripts_disabled"}
			if value == false {
				logFn("[!] %s\n", removedKeyErr.Error())
			} else {
				multiError = multierror.Append(multiError, removedKeyErr)
			}
			delete(serverSettings, key)
			var err error
			raw, err = json.Marshal(result.OrgSettings)
			if err != nil {
				multiError = multierror.Append(multiError, fmt.Errorf("failed to marshal org settings from %s: %w", settingsFilePath, err))
			}
		}

		// Validate unknown keys in org_settings section.
		multiError = multierror.Append(multiError, validateYAMLKeys(raw, reflect.TypeFor[GitOpsOrgSettings](), settingsFilePath, []string{"org_settings"})...)
		// TODO: Validate that integrations.(jira|zendesk)[].api_token is not empty or fleet.MaskedPassword
	}
	return multiError
}

// absPathFrom resolves a relative file path to an absolute one anchored at baseDir.
// Absolute paths are independent of any baseDir, so a later join to a baseDir
// is a guaranteed no-op — this lets paths authored in one gitops file survive being
// applied under a different file's baseDir.
func absPathFrom(baseDir, p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	if abs, err := physicalAbs(filepath.Join(baseDir, p)); err == nil {
		return abs
	}
	return filepath.Join(baseDir, p) // fallback: at least anchored
}

// ResolveFilePathsAbs rewrites the controls' file-path fields that are resolved at
// APPLY time to absolute paths against baseDir. Used when controls from
// unassigned.yml is applied onto the global config, which is applied
// under a different (global) baseDir — making these paths absolute means the
// apply-side join to a baseDir becomes a no-op, so paths authored relative to
// the no-team file (e.g. ../lib/...) keep working.
//
// Only fields resolved at apply time are touched. Deliberately excluded:
//   - controls.scripts and apple_settings/windows_settings profiles are already
//     resolved at parse time against the file's own dir (see parseControls), so
//     re-resolving here would double-anchor them.
func (c *GitOpsControls) ResolveFilePathsAbs(baseDir string) {
	if c.MacOSSetup == nil {
		return
	}
	c.MacOSSetup.MacOSSetupAssistant.Value = absPathFrom(baseDir, c.MacOSSetup.MacOSSetupAssistant.Value)
	c.MacOSSetup.Script.Value = absPathFrom(baseDir, c.MacOSSetup.Script.Value)
	for _, sw := range c.MacOSSetup.Software.Value {
		if sw != nil {
			sw.PackagePath = absPathFrom(baseDir, sw.PackagePath)
		}
	}
}

// updateOrgSettingsPaths replaces every file path in org_settings with the result of update.
func updateOrgSettingsPaths(orgSettings map[string]any, update func(path string) string) {
	updateKey := func(settings map[string]any, key string) {
		if path, ok := settings[key].(string); ok && path != "" {
			settings[key] = update(path)
		}
	}

	if orgInfo, ok := orgSettings["org_info"].(map[string]any); ok {
		updateKey(orgInfo, "org_logo_path_light_mode")
		updateKey(orgInfo, "org_logo_path_dark_mode")
	}
	if rules, ok := orgSettings["yara_rules"].([]any); ok {
		for _, r := range rules {
			if rule, ok := r.(map[string]any); ok {
				updateKey(rule, "path")
			}
		}
	}
	if mdm, ok := orgSettings["mdm"].(map[string]any); ok {
		updateKey(mdm, "end_user_license_agreement")
		updateKey(mdm, "windows_eula")
	}
}

// reanchorOrgSettingsPaths rewrites the relative path-bearing fields inside org_settings
// to be absolute against orgSettingsDir. Without this, paths authored in a nested
// org_settings file are later resolved against the main file's baseDir.
func reanchorOrgSettingsPaths(orgSettings map[string]any, orgSettingsDir string) {
	updateOrgSettingsPaths(orgSettings, func(path string) string {
		return absPathFrom(orgSettingsDir, path)
	})
}

// validateOrgInfoLogo rejects org_info configurations that specify both a path
// and a URL for the same mode.
func validateOrgInfoLogo(orgSettings map[string]any, multiError *multierror.Error) *multierror.Error {
	orgInfo, _ := orgSettings["org_info"].(map[string]any)
	if orgInfo == nil {
		return multiError
	}
	check := func(mode, pathKey, urlKey string) {
		path, _ := orgInfo[pathKey].(string)
		urlVal, _ := orgInfo[urlKey].(string)
		if path != "" && urlVal != "" {
			multiError = multierror.Append(multiError, fmt.Errorf(
				"org_settings.org_info: cannot specify both '%s' and '%s' for %s mode; choose one",
				pathKey, urlKey, mode,
			))
		}
	}
	check("dark", "org_logo_path_dark_mode", "org_logo_url_dark_mode")
	check("light", "org_logo_path_light_mode", "org_logo_url_light_mode")
	return multiError
}

// Verify that if SSO is enabled, the IdP is completely configured: idp_name,
// entity_id, and at least one of metadata/metadata_url must all be set. This
// mirrors the server-side complete-IdP predicate enforced by
// validateSSOProviderSettings in overwrite (gitops) mode, so the user gets the
// same rejection early at parse time. One error is emitted per missing piece.
func validateSSOConfig(orgSettings map[string]any, multiError *multierror.Error) *multierror.Error {
	if sso, ok := orgSettings["sso_settings"].(map[string]any); ok {
		enabled, _ := sso["enable_sso"].(bool)
		if !enabled {
			return multiError
		}
		idpName, _ := sso["idp_name"].(string)
		entityID, _ := sso["entity_id"].(string)
		metadata, _ := sso["metadata"].(string)
		metadataURL, _ := sso["metadata_url"].(string)
		if idpName == "" {
			multiError = multierror.Append(multiError, errors.New(
				"When org_settings.sso_settings.enable_sso is true, idp_name must be set",
			))
		}
		if entityID == "" {
			multiError = multierror.Append(multiError, errors.New(
				"When org_settings.sso_settings.enable_sso is true, entity_id must be set",
			))
		}
		if metadata == "" && metadataURL == "" {
			multiError = multierror.Append(multiError, errors.New(
				"When org_settings.sso_settings.enable_sso is true, either metadata or metadata_url must be set",
			))
		}
	}
	return multiError
}

// normalizeMDMSSOConfig, normalizes the MDM SSO configuration by trimming whitespaces.
func normalizeMDMSSOConfig(orgSettings map[string]any, multiError *multierror.Error) *multierror.Error {
	mdm, _ := orgSettings["mdm"].(map[string]any)
	if mdm == nil {
		return multiError
	}
	eua, _ := mdm["end_user_authentication"].(map[string]any)
	if eua == nil {
		return multiError
	}
	if v, ok := eua["idp_name"].(string); ok {
		eua["idp_name"] = strings.TrimSpace(v)
	}
	if v, ok := eua["entity_id"].(string); ok {
		eua["entity_id"] = strings.TrimSpace(v)
	}
	if v, ok := eua["metadata"].(string); ok {
		eua["metadata"] = strings.TrimSpace(v)
	}
	if v, ok := eua["metadata_url"].(string); ok {
		eua["metadata_url"] = strings.TrimSpace(v)
	}
	return multiError
}

// validateGitOpsConfig validates the `org_settings.gitops` block at parse time
// to mirror the server-side checks in ModifyAppConfig. The `exceptions`
// sub-block is not yet supported via YAML and is rejected here; the
// server-side strip in DoGitOps remains as defense in depth.
func validateGitOpsConfig(orgSettings map[string]any, multiError *multierror.Error) *multierror.Error {
	gitops, _ := orgSettings["gitops"].(map[string]any)
	if gitops == nil {
		return multiError
	}

	if _, ok := gitops["exceptions"]; ok {
		multiError = multierror.Append(multiError, errors.New(
			"org_settings.gitops.exceptions is not supported via GitOps; set exceptions in the Fleet UI",
		))
	}

	modeEnabled, _ := gitops["gitops_mode_enabled"].(bool)
	repoURL, _ := gitops["repository_url"].(string)

	if modeEnabled && repoURL == "" {
		multiError = multierror.Append(multiError, errors.New(
			"org_settings.gitops.repository_url is required when gitops_mode_enabled is true",
		))
	}

	if repoURL != "" {
		parsed, err := url.Parse(repoURL)
		if err != nil {
			multiError = multierror.Append(multiError, fmt.Errorf(
				"org_settings.gitops.repository_url is invalid: %v", err,
			))
		} else if parsed.Scheme != "http" && parsed.Scheme != "https" {
			multiError = multierror.Append(multiError, errors.New(
				"org_settings.gitops.repository_url must include protocol (e.g. https://)",
			))
		}
	}

	return multiError
}

func parseTeamSettings(raw json.RawMessage, result *GitOps, baseDir string, filePath string, multiError *multierror.Error) *multierror.Error {
	var teamSettingsTop fleet.BaseItem
	if err := json.Unmarshal(raw, &teamSettingsTop); err != nil {
		return multierror.Append(multiError, MaybeParseTypeError(filePath, []string{"settings"}, err))
	}
	noError := true
	settingsFilePath := filePath
	if teamSettingsTop.Path != nil {
		settingsFilePath = *teamSettingsTop.Path
		resolvedPath, err := result.resolver.resolve(baseDir, *teamSettingsTop.Path)
		if err != nil {
			return multierror.Append(multiError, err)
		}
		fileBytes, err := os.ReadFile(resolvedPath)
		if err != nil {
			noError = false
			multiError = multierror.Append(multiError, fmt.Errorf("failed to read fleet settings file %s: %v", *teamSettingsTop.Path, err))
		} else {
			// Replace $var and ${var} with env values.
			fileBytes, err = ExpandEnvBytes(fileBytes)
			if err != nil {
				noError = false
				multiError = multierror.Append(
					multiError, fmt.Errorf("failed to expand environment in file %s: %v", *teamSettingsTop.Path, err),
				)
			} else {
				var pathTeamSettings fleet.BaseItem
				if err := YamlUnmarshal(fileBytes, &pathTeamSettings); err != nil {
					noError = false
					multiError = multierror.Append(
						multiError, MaybeParseTypeError(*teamSettingsTop.Path, []string{"settings"}, err),
					)
				} else {
					if pathTeamSettings.Path != nil {
						noError = false
						multiError = multierror.Append(
							multiError,
							fmt.Errorf("nested paths are not supported: %s in %s", *pathTeamSettings.Path, *teamSettingsTop.Path),
						)
					} else {
						raw = fileBytes
						var fileTeamSettings map[string]any
						if err := YamlUnmarshal(fileBytes, &fileTeamSettings); err == nil {
							if err := RejectRemovedKeys(map[string]any{"settings": fileTeamSettings}, *teamSettingsTop.Path); err != nil {
								noError = false
								multiError = multierror.Append(multiError, err)
							}
						}
					}
				}
			}
		}
	}
	if noError {
		if err := YamlUnmarshal(raw, &result.TeamSettings); err != nil {
			// This error is currently unreachable because we know the file is valid YAML when we checked for nested path
			multiError = multierror.Append(multiError, MaybeParseTypeError(filePath, []string{"settings"}, err))
		} else {
			multiError = parseSecrets(result, multiError)
			// Validate webhook settings for regular teams
			multiError = validateTeamWebhookSettings(result.TeamSettings, multiError)
		}
		// Validate unknown keys in team settings section.
		multiError = multierror.Append(multiError, validateYAMLKeys(raw, reflect.TypeFor[GitOpsFleetSettings](), settingsFilePath, []string{"settings"})...)
	}
	return multiError
}

// validateTeamWebhookSettings validates webhook settings for regular teams
func validateTeamWebhookSettings(teamSettings map[string]any, multiError *multierror.Error) *multierror.Error {
	if webhookSettings, hasWebhook := teamSettings["webhook_settings"]; hasWebhook && webhookSettings != nil {
		webhookMap, ok := webhookSettings.(map[string]any)
		if !ok {
			return multierror.Append(multiError, errors.New("'settings.webhook_settings' must be an object or null"))
		}

		// Validate failing_policies_webhook if present
		if fpw, hasFPW := webhookMap["failing_policies_webhook"]; hasFPW && fpw != nil {
			if _, ok := fpw.(map[string]any); !ok {
				multiError = multierror.Append(multiError, errors.New("'settings.webhook_settings.failing_policies_webhook' must be an object or null"))
			}
		}

		// Validate host_activities_webhook if present
		if haw, hasHAW := webhookMap["host_activities_webhook"]; hasHAW && haw != nil {
			hawMap, ok := haw.(map[string]any)
			if !ok {
				multiError = multierror.Append(multiError, errors.New("'settings.webhook_settings.host_activities_webhook' must be an object or null"))
			} else if err := validateHostActivitiesWebhook(hawMap, "settings.webhook_settings.host_activities_webhook"); err != nil {
				multiError = multierror.Append(multiError, err)
			}
		}

		// Could add validation for other webhook types here in the future
		// e.g., host_status_webhook, vulnerabilities_webhook, etc.
	}
	return multiError
}

func validateHostActivitiesWebhook(hawMap map[string]any, keyPath string) error {
	for key, value := range hawMap {
		switch key {
		case "enable_host_activities_webhook":
			if value != nil {
				if _, ok := value.(bool); !ok {
					return fmt.Errorf("'%s.enable_host_activities_webhook' must be a boolean, got %T", keyPath, value)
				}
			}
		case "destination_url":
			if value != nil {
				if _, ok := value.(string); !ok {
					return fmt.Errorf("'%s.destination_url' must be a string, got %T", keyPath, value)
				}
			}
		default:
			return fmt.Errorf("unsupported option '%s' in %s - only 'enable_host_activities_webhook' and 'destination_url' are allowed", key, keyPath)
		}
	}
	return nil
}

// parseNoTeamSettings parses settings for "No Team" files, but only processes webhook_settings
func parseNoTeamSettings(raw json.RawMessage, result *GitOps, filePath string, multiError *multierror.Error) *multierror.Error {
	// Parse the raw JSON into a map to extract only webhook_settings
	var teamSettingsMap map[string]interface{}
	if err := json.Unmarshal(raw, &teamSettingsMap); err != nil {
		return multierror.Append(multiError, MaybeParseTypeError(filePath, []string{"settings"}, err))
	}

	// For No Team, only webhook_settings is allowed in settings
	// Jira/Zendesk integrations are not supported in gitops: https://github.com/fleetdm/fleet/issues/20287
	// Check for any other keys and error if found
	for key := range teamSettingsMap {
		if key != "webhook_settings" {
			multiError = multierror.Append(multiError,
				fmt.Errorf("unsupported settings option '%s' in %s - only 'webhook_settings' is allowed", key, filepath.Base(filePath)))
		}
	}

	// Initialize TeamSettings if nil
	if result.TeamSettings == nil {
		result.TeamSettings = make(map[string]interface{})
	}

	// For No Team, we only care about webhook_settings
	if webhookRaw, ok := teamSettingsMap["webhook_settings"]; ok {
		// Handle null webhook_settings (which means clear webhook settings)
		if webhookRaw == nil {
			// Store as nil to indicate webhook settings should be cleared
			result.TeamSettings["webhook_settings"] = nil
		} else {
			webhookMap, ok := webhookRaw.(map[string]any)
			if !ok {
				return multierror.Append(multiError, errors.New("'settings.webhook_settings' must be an object or null"))
			}
			for key := range webhookMap {
				if key != "failing_policies_webhook" && key != "host_activities_webhook" {
					multiError = multierror.Append(multiError,
						fmt.Errorf("unsupported webhook_settings option '%s' in %s - only 'failing_policies_webhook' and 'host_activities_webhook' are allowed", key, filepath.Base(filePath)))
				}
			}
			// If present, ensure failing_policies_webhook is an object or null
			if fpw, ok := webhookMap["failing_policies_webhook"]; ok && fpw != nil {
				if _, ok := fpw.(map[string]any); !ok {
					multiError = multierror.Append(multiError, errors.New("'settings.webhook_settings.failing_policies_webhook' must be an object or null"))
				}
			}
			if haw, ok := webhookMap["host_activities_webhook"]; ok && haw != nil {
				hawMap, ok := haw.(map[string]any)
				if !ok {
					multiError = multierror.Append(multiError, errors.New("'settings.webhook_settings.host_activities_webhook' must be an object or null"))
				} else {
					if err := validateHostActivitiesWebhook(hawMap, "settings.webhook_settings.host_activities_webhook"); err != nil {
						multiError = multierror.Append(multiError, err)
					}
				}
			}
			// Store the webhook settings for later processing
			result.TeamSettings["webhook_settings"] = webhookMap
		}
	}

	return multiError
}

func parseSecrets(result *GitOps, multiError *multierror.Error) *multierror.Error {
	var rawSecrets interface{}
	var ok bool
	if result.TeamName == nil {
		rawSecrets, ok = result.OrgSettings["secrets"]
	} else {
		rawSecrets, ok = result.TeamSettings["secrets"]
	}
	if !ok {
		// Allow omitting secrets key, resulting in a no-op for secrets.
		// Any secrets present on the server will be retained.
		return multiError
	}
	result.SecretsPresent = true
	// When secrets slice is empty, all secrets are removed.
	enrollSecrets := make([]*fleet.EnrollSecret, 0)
	if rawSecrets != nil {
		secrets, ok := rawSecrets.([]interface{})
		if !ok {
			return multierror.Append(multiError, errors.New("'secrets' must be a list of secret items"))
		}
		for _, enrollSecret := range secrets {
			var secret string
			var secretInterface interface{}
			secretMap, ok := enrollSecret.(map[string]interface{})
			if ok {
				secretInterface, ok = secretMap["secret"]
			}
			if ok {
				secret, ok = secretInterface.(string)
			}
			if !ok || secret == "" {
				multiError = multierror.Append(
					multiError, errors.New("each item in 'secrets' must have a 'secret' key containing an ASCII string value"),
				)
				break
			}
			enrollSecrets = append(
				enrollSecrets, &fleet.EnrollSecret{Secret: secret},
			)
		}
	}
	if result.TeamName == nil {
		result.OrgSettings["secrets"] = enrollSecrets
	} else {
		result.TeamSettings["secrets"] = enrollSecrets
	}
	return multiError
}

// parseCustomHostVitals parses the top-level `custom_host_vitals:` key.
// Global-only: custom host vital definitions aren't team-scoped, so the key
// isn't valid on a team file. An empty (or explicitly null) list is a
// declarative clear-all, same as an absent secrets/yara_rules list.
func parseCustomHostVitals(top map[string]json.RawMessage, result *GitOps, filePath string, multiError *multierror.Error) *multierror.Error {
	raw := top["custom_host_vitals"]

	if !result.global() {
		return multierror.Append(multiError, errors.New("'custom_host_vitals' cannot be set on a fleet file"))
	}

	result.CustomHostVitals = []fleet.CustomHostVital{}
	if len(raw) == 0 || string(raw) == "null" {
		return multiError
	}

	var vitals []GitOpsCustomHostVital
	if err := json.Unmarshal(raw, &vitals); err != nil {
		return multierror.Append(multiError, MaybeParseTypeError(filePath, []string{"custom_host_vitals"}, err))
	}
	// Validate unknown keys in the custom_host_vitals section.
	multiError = multierror.Append(multiError, validateRawKeys(raw, reflect.TypeFor[[]GitOpsCustomHostVital](), filePath, []string{"custom_host_vitals"})...)

	for _, v := range vitals {
		if err := fleet.ValidateCustomHostVitalName(v.Name); err != nil {
			multiError = multierror.Append(multiError, fmt.Errorf("'custom_host_vitals': %w", err))
			continue
		}
		result.CustomHostVitals = append(result.CustomHostVitals, fleet.CustomHostVital{Name: v.Name})
	}

	return multiError
}

func parseAgentOptions(top map[string]json.RawMessage, result *GitOps, baseDir string, logFn Logf, filePath string, multiError *multierror.Error) *multierror.Error {
	agentOptionsRaw, ok := top["agent_options"]
	if result.IsNoTeam() {
		if ok {
			logFn("[!] 'agent_options' is not supported in %s. This key will be ignored.\n", filepath.Base(filePath))
		}
		return multiError
	} else if !ok {
		return multierror.Append(multiError, errors.New("'agent_options' is required"))
	}
	var agentOptionsTop fleet.BaseItem
	if err := json.Unmarshal(agentOptionsRaw, &agentOptionsTop); err != nil {
		multiError = multierror.Append(multiError, MaybeParseTypeError(filePath, []string{"agent_options"}, err))
	} else {
		if agentOptionsTop.Path == nil {
			result.AgentOptions = &agentOptionsRaw
		} else {
			resolvedPath, err := result.resolver.resolve(baseDir, *agentOptionsTop.Path)
			if err != nil {
				return multierror.Append(multiError, err)
			}
			fileBytes, err := os.ReadFile(resolvedPath)
			if err != nil {
				return multierror.Append(multiError, fmt.Errorf("failed to read agent options file %s: %v", *agentOptionsTop.Path, err))
			}
			// Replace $var and ${var} with env values.
			fileBytes, err = ExpandEnvBytes(fileBytes)
			if err != nil {
				multiError = multierror.Append(
					multiError, fmt.Errorf("failed to expand environment in file %s: %v", *agentOptionsTop.Path, err),
				)
			} else {
				var pathAgentOptions fleet.BaseItem
				if err := YamlUnmarshal(fileBytes, &pathAgentOptions); err != nil {
					return multierror.Append(
						multiError, MaybeParseTypeError(*agentOptionsTop.Path, []string{"agent_options"}, err),
					)
				}
				if pathAgentOptions.Path != nil {
					return multierror.Append(
						multiError,
						fmt.Errorf("nested paths are not supported: %s in %s", *pathAgentOptions.Path, *agentOptionsTop.Path),
					)
				}
				var raw json.RawMessage
				if err := YamlUnmarshal(fileBytes, &raw); err != nil {
					// This error is currently unreachable because we know the file is valid YAML when we checked for nested path
					return multierror.Append(
						multiError, MaybeParseTypeError(*agentOptionsTop.Path, []string{"agent_options"}, err),
					)
				}
				result.AgentOptions = &raw
			}
		}
	}
	return multiError
}

func parseControls(top map[string]json.RawMessage, result *GitOps, logFn Logf, yamlFilename string, multiError *multierror.Error) *multierror.Error {
	controlsRaw, ok := top["controls"]
	if !ok {
		// Nothing to do, return.
		return multiError
	}

	controlsRaw, _, err := rewriteNewToOldKeys(controlsRaw, &GitOpsControls{})
	if err != nil {
		return multierror.Append(multiError, fmt.Errorf("failed to rewrite controls keys: %v", err))
	}

	var controlsTop GitOpsControls
	if err := json.Unmarshal(controlsRaw, &controlsTop); err != nil {
		return multierror.Append(multiError, MaybeParseTypeError(yamlFilename, []string{"controls"}, err))
	}
	// Validate unknown keys in controls section.
	multiError = multierror.Append(multiError, validateRawKeys(controlsRaw, reflect.TypeFor[GitOpsControls](), yamlFilename, []string{"controls"})...)
	controlsTop.Defined = true

	controlsFilePath := yamlFilename
	multiError = multierror.Append(multiError, processControlsPathIfNeeded(controlsTop, result, controlsFilePath)...)

	// apple_account_provisioning, enable_profile_validation and
	// only_allow_android_zero_touch_enrollment are global-only MDM settings (they
	// map to global AppConfig.MDM). Reject them in a specific team's file; they
	// belong in the global configuration (or the no-team/unassigned file).
	// Checked after path resolution, so a referenced controls file can't bypass it.
	if !result.global() && !result.IsNoTeam() && !result.IsUnassignedTeam() {
		if result.Controls.AppleAccountProvisioning != nil {
			multiError = multierror.Append(multiError, fmt.Errorf(
				"%s: apple_account_provisioning can only be configured in the global configuration, not for a specific fleet", yamlFilename,
			))
		}
		if result.Controls.EnableProfileValidation != nil {
			multiError = multierror.Append(multiError, fmt.Errorf(
				"%s: enable_profile_validation can only be configured in the global configuration, not for a specific fleet", yamlFilename,
			))
		}
		if result.Controls.OnlyAllowAndroidZeroTouchEnrollment != nil {
			multiError = multierror.Append(multiError, fmt.Errorf(
				"%s: only_allow_android_zero_touch_enrollment can only be configured in the global configuration, not for a specific fleet", yamlFilename,
			))
		}
	}

	controlsDir := filepath.Dir(controlsFilePath)
	var scriptErrs []error
	result.Controls.Scripts, scriptErrs = resolveScriptPaths(result.Controls.Scripts, controlsDir, logFn, result.resolver)
	for _, err := range scriptErrs {
		multiError = multierror.Append(multiError, fmt.Errorf("failed to parse scripts list in %s: %v", controlsFilePath, err))
	}

	// Find Fleet secrets in scripts.
	for _, script := range result.Controls.Scripts {
		fileBytes, err := os.ReadFile(*script.Path)
		if err != nil {
			return multierror.Append(multiError, fmt.Errorf("failed to read scripts file %s: %v", *script.Path, err))
		}
		err = LookupEnvSecrets(string(fileBytes), result.FleetSecrets)
		if err != nil {
			return multierror.Append(multiError, err)
		}
	}

	// Find the Fleet Secrets in the macos setup script file
	if result.Controls.MacOSSetup != nil {
		if result.Controls.MacOSSetup.Software.Set && len(result.Controls.MacOSSetup.Software.Value) > 0 {
			logFn("[!] 'controls.setup_experience.software' is deprecated; set 'setup_experience: true' on individual items under 'software.packages', 'software.app_store_apps', or 'software.fleet_maintained_apps' instead.\n")
		}
		if result.Controls.MacOSSetup.Script.Set {
			if logging.TopicEnabled(logging.DeprecatedFieldTopic) {
				teamName := unassignedTeamName
				if !result.IsGlobal() && !result.IsNoTeam() {
					teamName = *result.TeamName
				}
				logFn("[!] The setup experience script (controls.setup_experience.macos_script) is deprecated for fleet %q. Use a script-only package instead.\n", teamName)
			}
			// confineApplyTimePaths reports a refused path.
			if startupScriptPath, err := result.resolver.resolve(controlsDir, result.Controls.MacOSSetup.Script.Value); err == nil {
				fileBytes, err := os.ReadFile(startupScriptPath)
				if err != nil {
					return multierror.Append(multiError, fmt.Errorf("failed to read setup_experience script file %s: %v", startupScriptPath, err))
				}
				err = LookupEnvSecrets(string(fileBytes), result.FleetSecrets)
				if err != nil {
					return multierror.Append(multiError, err)
				}
			}
		}
	}

	// Validate that name_template, if present, is a string, and collect any
	// $FLEET_SECRET_ it references so GitOps uploads it (its placeholder is left
	// in the template for the server to validate and expand).
	if result.Controls.NameTemplate != nil {
		if tmpl, ok := result.Controls.NameTemplate.(string); !ok {
			multiError = multierror.Append(multiError, fmt.Errorf("'controls.name_template' must be a string in %s", controlsFilePath))
		} else if err := LookupEnvSecrets(tmpl, result.FleetSecrets); err != nil {
			multiError = multierror.Append(multiError, err)
		}
	}

	for _, c := range []struct {
		key   string
		value any
	}{
		{"enable_disk_encryption", result.Controls.EnableDiskEncryption},
		{"macos_recovery_lock_password_enabled", result.Controls.EnableRecoveryLockPassword},
		{"windows_require_bitlocker_pin", result.Controls.RequireBitLockerPIN},
	} {
		if _, ok := c.value.(bool); c.value != nil && !ok {
			multiError = multierror.Append(multiError, fmt.Errorf("'controls.%s' must be a boolean in %s", c.key, controlsFilePath))
		}
	}

	// Find Fleet secrets in profiles
	if result.Controls.MacOSSettings != nil {
		macOSSettings, err := reparseSettings[fleet.GitOpsMacOSSettings](result.Controls.MacOSSettings, controlsFilePath, "apple_settings")
		if err != nil {
			return multierror.Append(multiError, err)
		}

		// An activation names exactly one declaration in its
		// StandardConfigurations, so it can't be attached to a glob.
		for _, cs := range macOSSettings.CustomSettings {
			if cs.Activation != "" && cs.Paths != "" {
				multiError = multierror.Append(multiError,
					fmt.Errorf(`profile %q cannot use "activation" with "paths"; use "path" for a single profile`, cs.Paths))
			}
		}

		// Expand globs in profile paths.
		var errs []error
		macGlobOpts := GlobExpandOptions{
			AllowedExtensions: map[string]bool{".mobileconfig": true, ".json": true},
			LogFn:             logFn,
			Resolver:          result.resolver,
		}
		multiError = multierror.Append(multiError, validateProfileSpecNames(macOSSettings.CustomSettings, controlsDir, "apple_settings", macGlobOpts)...)
		macOSSettings.CustomSettings, errs = expandBaseItems(macOSSettings.CustomSettings, controlsDir, "profile", macGlobOpts)
		multiError = multierror.Append(multiError, errs...)
		// Then resolve the paths to absolute and find Fleet secrets in the profile files.
		for i := range macOSSettings.CustomSettings {

			err := resolveAndUpdateProfilePath(&macOSSettings.CustomSettings[i], result)
			if err != nil {
				return multierror.Append(multiError, err)
			}
			// expandBaseItems only knows about path/paths, so the activation path
			// is still relative to the controls file here.
			err = resolveAndUpdateActivationPath(&macOSSettings.CustomSettings[i], controlsDir, result)
			if err != nil {
				return multierror.Append(multiError, err)
			}
		}

		// Apple DDM assets follow the same path/paths + secret handling as
		// profiles, so reuse the same expansion and resolution helpers.
		macOSSettings.Assets, errs = expandBaseItems(macOSSettings.Assets, controlsDir, "asset", GlobExpandOptions{
			AllowedExtensions:      map[string]bool{".json": true},
			RequireExtensionOnPath: true,
			LogFn:                  logFn,
			Resolver:               result.resolver,
		})
		multiError = multierror.Append(multiError, errs...)
		for i := range macOSSettings.Assets {
			err := resolveAndUpdateProfilePath(&macOSSettings.Assets[i], result)
			if err != nil {
				return multierror.Append(multiError, err)
			}
		}

		result.Controls.MacOSSettings = macOSSettings
	}
	if result.Controls.WindowsSettings != nil {
		windowsSettings, err := reparseSettings[fleet.GitOpsWindowsSettings](result.Controls.WindowsSettings, controlsFilePath, "windows_settings")
		if err != nil {
			return multierror.Append(multiError, err)
		}

		if windowsSettings.CustomSettings.Valid {
			var errs []error
			winGlobOpts := GlobExpandOptions{
				AllowedExtensions: map[string]bool{".xml": true},
				LogFn:             logFn,
				Resolver:          result.resolver,
			}
			multiError = multierror.Append(multiError, validateProfileSpecNames(windowsSettings.CustomSettings.Value, controlsDir, "windows_settings", winGlobOpts)...)
			windowsSettings.CustomSettings.Value, errs = expandBaseItems(windowsSettings.CustomSettings.Value, controlsDir, "profile", winGlobOpts)
			multiError = multierror.Append(multiError, errs...)

			for i := range windowsSettings.CustomSettings.Value {
				err := resolveAndUpdateProfilePath(&windowsSettings.CustomSettings.Value[i], result)
				if err != nil {
					return multierror.Append(multiError, err)
				}
			}
		}

		result.Controls.WindowsSettings = windowsSettings
	}
	if result.Controls.LinuxSettings != nil {
		linuxSettings, err := reparseSettings[fleet.LinuxSettings](result.Controls.LinuxSettings, controlsFilePath, "linux_settings")
		if err != nil {
			return multierror.Append(multiError, err)
		}

		result.Controls.LinuxSettings = linuxSettings
	}

	if result.Controls.AndroidSettings != nil {
		androidSettings, err := reparseSettings[fleet.GitOpsAndroidSettings](result.Controls.AndroidSettings, controlsFilePath, "android_settings")
		if err != nil {
			return multierror.Append(multiError, err)
		}

		if androidSettings.CustomSettings.Valid {
			var errs []error
			androidGlobOpts := GlobExpandOptions{
				AllowedExtensions: map[string]bool{".json": true},
				LogFn:             logFn,
				Resolver:          result.resolver,
			}
			multiError = multierror.Append(multiError, validateProfileSpecNames(androidSettings.CustomSettings.Value, controlsDir, "android_settings", androidGlobOpts)...)
			androidSettings.CustomSettings.Value, errs = expandBaseItems(androidSettings.CustomSettings.Value, controlsDir, "profile", androidGlobOpts)
			multiError = multierror.Append(multiError, errs...)
			for i := range androidSettings.CustomSettings.Value {
				err := resolveAndUpdateProfilePath(&androidSettings.CustomSettings.Value[i], result)
				if err != nil {
					return multierror.Append(multiError, err)
				}
			}
		}

		if androidSettings.Certificates.Valid {
			for i, cert := range androidSettings.Certificates.Value {
				if cert.Name == "" {
					multiError = multierror.Append(multiError, fmt.Errorf("android_settings.certificates[%d]: name is required", i))
				}
				if cert.CertificateAuthorityName == "" {
					multiError = multierror.Append(multiError, fmt.Errorf("android_settings.certificates[%d]: certificate_authority_name is required", i))
				}
				if cert.SubjectName == "" {
					multiError = multierror.Append(multiError, fmt.Errorf("android_settings.certificates[%d]: subject_name is required", i))
				}
			}
		}

		result.Controls.AndroidSettings = androidSettings
	}

	if err := validateOSUpdatesProfileConflict(result.Controls); err != nil {
		multiError = multierror.Append(multiError, err)
	}
	if err := validateDiskEncryptionProfileConflict(result.Controls); err != nil {
		multiError = multierror.Append(multiError, err)
	}

	return multiError
}

func reparseSettings[T any](v any, filePath, key string) (T, error) {
	var settings T
	data, err := json.Marshal(v)
	if err != nil {
		return settings, fmt.Errorf("failed to process controls.%s: %w", key, err)
	}
	data, _, err = rewriteNewToOldKeys(data, &settings)
	if err != nil {
		return settings, fmt.Errorf("failed to rewrite controls.%s keys: %w", key, err)
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		return settings, MaybeParseTypeError(filePath, []string{"controls", key}, err)
	}
	return settings, nil
}

// validateOSUpdatesProfileConflict rejects a config that both configures managed
// OS updates and includes a custom configuration profile that enforces OS
// updates. The server checks it for non-dry runs; we replicate it here against
// the incoming payload so dry-runs fail too.
func validateOSUpdatesProfileConflict(controls GitOpsControls) error {
	macOSConfigured := osUpdatesConfigured[fleet.AppleOSUpdateSettings](controls.MacOSUpdates)
	iOSConfigured := osUpdatesConfigured[fleet.AppleOSUpdateSettings](controls.IOSUpdates)
	iPadOSConfigured := osUpdatesConfigured[fleet.AppleOSUpdateSettings](controls.IPadOSUpdates)
	tvOSConfigured := osUpdatesConfigured[fleet.AppleOSUpdateSettings](controls.TvOSUpdates)
	if macOSConfigured || iOSConfigured || iPadOSConfigured || tvOSConfigured {
		macOSSettings, _ := controls.MacOSSettings.(fleet.GitOpsMacOSSettings)
		for _, profile := range macOSSettings.CustomSettings {
			contains, err := profileFileContains(profile.Path, apple_mdm.DeclarationTypeSoftwareUpdate)
			if err != nil {
				return err
			}
			if contains {
				return fmt.Errorf("controls.apple_settings.configuration_profiles[]: %s", fleet.OSUpdatesAlreadyConfiguredErrorMessage)
			}
		}
	}

	windowsConfigured := osUpdatesConfigured[fleet.WindowsUpdates](controls.WindowsUpdates)
	if windowsConfigured {
		windowsSettings, _ := controls.WindowsSettings.(fleet.GitOpsWindowsSettings)
		for _, profile := range windowsSettings.CustomSettings.Value {
			contains, err := windowsProfileFileTargetsReservedLocURI(profile.Path, syncml.FleetOSUpdateTargetLocURI)
			if err != nil {
				return err
			}
			if contains {
				return fmt.Errorf("controls.windows_settings.configuration_profiles[]: %s", fleet.OSUpdatesAlreadyConfiguredErrorMessage)
			}
		}
	}

	return nil
}

// validateDiskEncryptionProfileConflict rejects a file whose disk encryption settings and custom profiles conflict, using
// the server's classifiers on secret-expanded content. GitOps saves settings before profiles and a dry run saves
// neither, so only a client-side check catches the conflict before anything is applied. Unlike the server, it checks
// the end state, not settings turning on.
func validateDiskEncryptionProfileConflict(controls GitOpsControls) error {
	cfg := yamlDiskEncryptionConfig(controls)
	if cfg.MacOSEnabled || cfg.MacOSEscrowEnabled {
		macOSSettings, _ := controls.MacOSSettings.(fleet.GitOpsMacOSSettings)
		for _, profile := range macOSSettings.CustomSettings {
			if ext := strings.ToLower(filepath.Ext(profile.Path)); ext != ".mobileconfig" && ext != ".xml" {
				continue
			}
			contents, ok := readExpandedProfile(profile.Path)
			if !ok {
				continue
			}
			// Unparseable profiles are left to the upload's own validation.
			fileVault, escrow, err := mobileconfig.Mobileconfig(contents).DiskEncryptionPayloads()
			if err != nil {
				continue
			}
			cp := fleet.MDMAppleConfigProfile{HasFileVaultPayload: fileVault, HasFDERecoveryKeyEscrowPayload: escrow}
			if reason := cp.DiskEncryptionConflictReason(cfg); reason != "" {
				return fmt.Errorf("controls.apple_settings.configuration_profiles[]: %q: Couldn't add profile. %s", profileDisplayName(profile), reason)
			}
		}
	}

	if cfg.WindowsEnabled {
		windowsSettings, _ := controls.WindowsSettings.(fleet.GitOpsWindowsSettings)
		for _, profile := range windowsSettings.CustomSettings.Value {
			if strings.ToLower(filepath.Ext(profile.Path)) != ".xml" {
				continue
			}
			contents, ok := readExpandedProfile(profile.Path)
			if ok && fleet.SyncMLConflictsWithDiskEncryption(contents, cfg) {
				return fmt.Errorf("controls.windows_settings.configuration_profiles[]: %q: %s", profileDisplayName(profile), fleet.DiskEncryptionAlreadyEnforcedErrorMessage)
			}
		}
	}
	return nil
}

// yamlDiskEncryptionConfig returns the disk encryption settings the file declares; an omitted key is off. The
// deprecated controls.enable_disk_encryption turns on every platform.
func yamlDiskEncryptionConfig(controls GitOpsControls) fleet.DiskEncryptionConfig {
	var cfg fleet.DiskEncryptionConfig
	if on, _ := controls.EnableDiskEncryption.(bool); on {
		cfg.MacOSEnabled, cfg.MacOSEscrowEnabled, cfg.WindowsEnabled = true, true, true
	}
	if s, ok := controls.MacOSSettings.(fleet.GitOpsMacOSSettings); ok {
		cfg.MacOSEnabled = cfg.MacOSEnabled || s.EnableDiskEncryption.Value
		cfg.MacOSEscrowEnabled = cfg.MacOSEscrowEnabled || s.EnableEscrowDiskEncryptionKey.Value
	}
	if s, ok := controls.WindowsSettings.(fleet.GitOpsWindowsSettings); ok {
		cfg.WindowsEnabled = cfg.WindowsEnabled || s.EnableDiskEncryption.Value
	}
	return cfg
}

// readExpandedProfile reads a profile with env and $FLEET_SECRET_ variables expanded as the server will see it. Files
// that can't be read or expanded are skipped here; the upload reports them.
func readExpandedProfile(path string) ([]byte, bool) {
	if path == "" {
		return nil, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	b, err = ExpandEnvBytesIncludingSecrets(b)
	return b, err == nil
}

func profileDisplayName(profile fleet.MDMProfileSpec) string {
	if profile.Name != "" {
		return profile.Name
	}
	return filepath.Base(profile.Path)
}

// osUpdatesSettings is implemented by the OS update settings types that report
// whether managed OS updates are configured.
type osUpdatesSettings interface {
	Configured() bool
}

// osUpdatesConfigured unmarshals the raw controls value (e.g. controls.macos_updates)
// into T and reports whether it configures managed OS updates.
func osUpdatesConfigured[T osUpdatesSettings](v any) bool {
	if v == nil {
		return false
	}
	data, err := json.Marshal(v)
	if err != nil {
		return false
	}
	var settings T
	if err := json.Unmarshal(data, &settings); err != nil {
		return false
	}
	return settings.Configured()
}

// profileFileContains reports whether the profile file at path contains needle.
func profileFileContains(path, needle string) (bool, error) {
	if path == "" {
		return false, nil
	}
	fileBytes, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("failed to read profile file %s: %v", path, err)
	}
	return bytes.Contains(fileBytes, []byte(needle)), nil
}

// windowsProfileFileTargetsReservedLocURI reports whether the Windows profile file at path targets the given Fleet-reserved
// LocURI node.
func windowsProfileFileTargetsReservedLocURI(path, reservedLocURI string) (bool, error) {
	if path == "" {
		return false, nil
	}
	fileBytes, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("failed to read profile file %s: %v", path, err)
	}
	return fleet.ProfileTargetsReservedLocURI(fileBytes, reservedLocURI), nil
}

func processControlsPathIfNeeded(controlsTop GitOpsControls, result *GitOps, controlsFilePath string) []error {
	if controlsTop.Path == nil {
		result.Controls = controlsTop
		return nil
	}

	// There is a path attribute which points to the real controls section in a separate file, so we need to process that.
	// Paths in the separate file still resolve against the main file's directory. Existing repos rely on it.
	resolvedPath, err := result.resolver.resolve(filepath.Dir(controlsFilePath), *controlsTop.Path)
	if err != nil {
		return []error{err}
	}
	fileBytes, err := os.ReadFile(resolvedPath)
	if err != nil {
		return []error{fmt.Errorf("failed to read controls file %s: %v", *controlsTop.Path, err)}
	}

	// Replace $var and ${var} with env values.
	fileBytes, err = ExpandEnvBytes(fileBytes)
	if err != nil {
		return []error{fmt.Errorf("failed to expand environment in file %s: %v", *controlsTop.Path, err)}
	}

	var errs []error
	var pathControls GitOpsControls
	jsonBytes, err := yaml.YAMLToJSON(fileBytes)
	if err != nil {
		return []error{MaybeParseTypeError(*controlsTop.Path, []string{"controls"}, fmt.Errorf("failed to unmarshal YAML to JSON: %w", err))}
	}
	jsonBytes, _, err = rewriteNewToOldKeys(jsonBytes, &GitOpsControls{})
	if err != nil {
		return []error{fmt.Errorf("failed to rewrite controls keys in %s: %v", *controlsTop.Path, err)}
	}
	if err := json.Unmarshal(jsonBytes, &pathControls); err != nil {
		return []error{MaybeParseTypeError(*controlsTop.Path, []string{"controls"}, err)}
	}
	// Validate unknown keys in path-referenced controls file.
	errs = append(errs, validateYAMLKeys(fileBytes, reflect.TypeFor[GitOpsControls](), *controlsTop.Path, []string{"controls"})...)
	if pathControls.Path != nil {
		return append(errs, fmt.Errorf("nested paths are not supported: %s in %s", *pathControls.Path, *controlsTop.Path))
	}
	pathControls.Defined = true
	result.Controls = pathControls
	return errs
}

func resolveAndUpdateActivationPath(profile *fleet.MDMProfileSpec, baseDir string, result *GitOps) error {
	if profile.Activation == "" {
		return nil
	}
	resolved, err := result.resolver.resolve(baseDir, profile.Activation)
	if err != nil {
		return err
	}
	resolved, err = physicalAbs(resolved)
	if err != nil {
		return fmt.Errorf("failed to resolve activation path %s: %v", profile.Activation, err)
	}
	profile.Activation = resolved
	fileBytes, err := os.ReadFile(resolved)
	if err != nil {
		return fmt.Errorf("failed to read activation file %s: %v", resolved, err)
	}
	return LookupEnvSecrets(string(fileBytes), result.FleetSecrets)
}

// validateProfileSpecNames rejects a "name" on a "paths" glob that matches
// more than one file: the glob expands to one profile per file and names are
// unique per fleet, so a single name can't cover them. A description can, like
// labels. Runs before expansion, which is the last point the pattern is known.
func validateProfileSpecNames(specs []fleet.MDMProfileSpec, baseDir, settingsKey string, opts GlobExpandOptions) []error {
	// the expansion that follows logs the same skipped files
	opts.LogFn = func(string, ...any) {}
	var errs []error
	for _, spec := range specs {
		if strings.TrimSpace(spec.Name) == "" || spec.Paths == "" || !containsGlobMeta(spec.Paths) {
			continue
		}
		matches, err := expandGlobPattern(spec.Paths, baseDir, "profile", opts)
		if err != nil {
			// reported again, with context, by the expansion that follows
			continue
		}
		if len(matches) > 1 {
			errs = append(errs, fmt.Errorf(`controls.%s.configuration_profiles[]: "name" can't be used with a "paths" glob that matches more than one file (%q matched %d); use "path" for a single profile`,
				settingsKey, spec.Paths, len(matches)))
		}
	}
	return errs
}

func resolveAndUpdateProfilePath(profile *fleet.MDMProfileSpec, result *GitOps) error {
	// Path has already been resolved by expandBaseItems; just ensure it's absolute.
	var err error
	profile.Path, err = physicalAbs(profile.Path)
	if err != nil {
		return fmt.Errorf("failed to resolve profile path %s: %v", profile.Path, err)
	}
	fileBytes, err := os.ReadFile(profile.Path)
	if err != nil {
		return fmt.Errorf("failed to read profile file %s: %v", profile.Path, err)
	}
	err = LookupEnvSecrets(string(fileBytes), result.FleetSecrets)
	if err != nil {
		return err
	}
	return nil
}

func resolveAndReturnFileBytes(path string) ([]byte, error) {
	resolved, err := physicalAbs(path)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve path %s: %v", path, err)
	}
	fileBytes, err := os.ReadFile(resolved)
	if err != nil {
		return nil, fmt.Errorf("failed to read file %s: %v", resolved, err)
	}

	return fileBytes, nil
}

// defaultAllowedExtensions is the default set of file extensions allowed for
// glob expansion (YAML files). Entity types that need different extensions
// (e.g. scripts) should override this in their GlobExpandOptions.
var defaultAllowedExtensions = map[string]bool{
	".yml":  true,
	".yaml": true,
}

// allowedScriptExtensions is the set of file extensions allowed for scripts.
var allowedScriptExtensions = map[string]bool{
	".sh":  true,
	".ps1": true,
	".py":  true,
}

// GlobExpandOptions configures how flattenBaseItems expands glob patterns.
type GlobExpandOptions struct {
	// AllowedExtensions filters glob results to only these extensions.
	// Files with other extensions are skipped with a warning.
	// Defaults to {".yml", ".yaml"} if nil.
	AllowedExtensions map[string]bool
	// RequireUniqueBasenames, if true, returns an error when two items resolve to the
	// same filename (filepath.Base).
	RequireUniqueBasenames bool
	// RequireFileReference, if true, returns an error when an item has neither
	// "path" nor "paths" set. When false, such items are passed through unchanged.
	RequireFileReference bool
	// RequireExtensionOnPath, if true, applies AllowedExtensions to "path" too, not only to "paths".
	RequireExtensionOnPath bool
	// Resolver confines the paths to the GitOps root directory. Required for items that reference a file.
	Resolver *pathResolver
	// Optional function to log warnings (e.g. about files skipped due to extension mismatch).
	LogFn Logf
}

func (o *GlobExpandOptions) setDefaults() {
	if o.AllowedExtensions == nil {
		o.AllowedExtensions = defaultAllowedExtensions
	}
	if o.LogFn == nil {
		o.LogFn = func(_ string, _ ...any) {}
	}
}

// containsGlobMeta returns true if the string contains glob metacharacters.
func containsGlobMeta(s string) bool {
	return strings.ContainsAny(s, "*?[{")
}

// expandGlobPattern expands a glob pattern relative to baseDir and returns
// all of the matching files with allowed extensions.
func expandGlobPattern(pattern string, baseDir string, entityType string, opts GlobExpandOptions) ([]string, error) {
	if err := opts.Resolver.checkGlob(baseDir, pattern); err != nil {
		return nil, err
	}
	matches, err := doublestar.FilepathGlob(resolveRelativePath(baseDir, pattern))
	if err != nil {
		return nil, fmt.Errorf("invalid glob pattern %q: %w", pattern, err)
	}

	var result []string
	for _, match := range matches {
		match = filepath.Clean(match)
		checkErr := opts.Resolver.check(match)
		if errors.Is(checkErr, errInsideGitDir) {
			continue // patterns like ../* and **/*.sh can match there in a normal repo
		}
		allowed := opts.AllowedExtensions[strings.ToLower(filepath.Ext(match))]
		if checkErr != nil {
			if !allowed {
				continue // don't log the name of a file outside the root
			}
			return nil, opts.Resolver.describe(pattern, checkErr)
		}
		if allowed {
			if err := opts.Resolver.checkUTF8(pattern, match); err != nil {
				return nil, err
			}
		}
		info, err := os.Stat(match)
		if err != nil {
			return nil, fmt.Errorf("failed to stat %s: %w", match, err)
		}
		if info.IsDir() {
			continue
		}
		if !allowed {
			opts.LogFn("[!] glob pattern %q matched non-%s file %q, skipping\n", pattern, entityType, match)
			continue
		}
		result = append(result, match)
	}

	slices.Sort(result)
	return result, nil
}

// checkGlobBaseDir returns an error if the directory part of a glob pattern
// (which may itself contain glob metacharacters) matches no existing directory.
func checkGlobBaseDir(pattern string, baseDir string, entityType string, resolver *pathResolver) error {
	// A {a,b} group can span the last separator ("{reports/*.yml,policies/*.yml}"),
	// so each alternative is split into its own directory pattern.
	var dirPatterns []string
	for _, alt := range expandBraceAlternatives(filepath.ToSlash(pattern)) {
		dirPattern := filepath.Dir(resolveRelativePath(baseDir, alt))
		matches, err := doublestar.FilepathGlob(dirPattern)
		if err != nil {
			return fmt.Errorf("invalid glob pattern %q: %w", pattern, err)
		}
		for _, match := range matches {
			// A directory outside the root counts as missing, so the result doesn't tell whether it exists.
			if resolver.check(match) != nil {
				continue
			}
			if info, err := os.Stat(match); err == nil && info.IsDir() {
				return nil
			}
		}
		dirPatterns = append(dirPatterns, fmt.Sprintf("%q", dirPattern))
	}
	return fmt.Errorf(`%s "paths" %q matched no files: no directory matches %s`, entityType, pattern, strings.Join(dirPatterns, " or "))
}

// expandBraceAlternatives returns one pattern per alternative of each {a,b}
// group in pattern. A pattern without a complete group is returned as is.
func expandBraceAlternatives(pattern string) []string {
	depth, start := 0, 0
	var commas []int
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			i++
		case '[':
			// Braces and commas inside a character class are literal.
			for j := i + 1; j < len(pattern); j++ {
				if pattern[j] == '\\' {
					j++
				} else if pattern[j] == ']' {
					i = j
					break
				}
			}
		case '{':
			if depth == 0 {
				start, commas = i, nil
			}
			depth++
		case ',':
			if depth == 1 {
				commas = append(commas, i)
			}
		case '}':
			if depth == 0 {
				continue
			}
			depth--
			if depth > 0 {
				continue
			}
			bounds := append(append([]int{start}, commas...), i)
			var out []string
			for j := 1; j < len(bounds); j++ {
				alt := pattern[:start] + pattern[bounds[j-1]+1:bounds[j]] + pattern[i+1:]
				out = append(out, expandBraceAlternatives(alt)...)
			}
			return out
		}
	}
	return []string{pattern}
}

// expandBaseItems validates path/paths fields on each entity (e.g. Label), expands glob
// patterns in "paths" entries, and returns a flat list where every entity with
// a file reference has only Path set (resolved to an absolute path). Entities
// without path/paths are passed through unchanged unless
// opts.RequireFileReference is set, in which case an error is returned.
// Errors are collected rather than returned early, so callers get all
// problems in one pass.
func expandBaseItems[T any, PT interface {
	*T
	fleet.SupportsFileInclude
}](inputEntities []T, baseDir string, entityType string, opts GlobExpandOptions) ([]T, []error) {
	opts.setDefaults()
	var result []T
	var errs []error
	seenBasenames := make(map[string]string) // basename -> source (path or pattern)

	for _, entity := range inputEntities {
		baseItem := PT(&entity).GetBaseItem()
		hasPath := baseItem.Path != nil
		hasPaths := baseItem.Paths != nil

		switch {
		case hasPath && hasPaths:
			errs = append(errs, fmt.Errorf(`%s entry cannot have both "path" and "paths" fields`, entityType))
			continue
		// Inline entity (no file reference).
		case !hasPath && !hasPaths:
			if opts.RequireFileReference {
				errs = append(errs, fmt.Errorf(`%s entry has no "path" or "paths" field; check for a stray "-" in the list`, entityType))
				continue
			}
			result = append(result, entity)
		// Single path -- resolve to absolute path and add to result.
		case hasPath:
			resolved, err := opts.Resolver.resolve(baseDir, *baseItem.Path)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			// Reject glob metacharacters in "path:" only when the literal path
			// does not resolve to an existing file. This allows filenames that
			// contain literal glob metacharacters (e.g. Windows CSP names like
			// "[AllowSpotlightCollection].xml") to be referenced via "path:".
			if containsGlobMeta(*baseItem.Path) {
				if _, err := os.Stat(resolved); err != nil {
					if os.IsNotExist(err) {
						errs = append(errs, fmt.Errorf(`%s "path" %q contains glob characters; use "paths" for glob patterns`, entityType, *baseItem.Path))
					} else {
						errs = append(errs, fmt.Errorf("failed to stat %s path %q: %w", entityType, resolved, err))
					}
					continue
				}
			}
			if opts.RequireExtensionOnPath && !opts.AllowedExtensions[strings.ToLower(filepath.Ext(resolved))] {
				errs = append(errs, fmt.Errorf(`%s "path" %q must have one of these extensions: %s`,
					entityType, *baseItem.Path, strings.Join(slices.Sorted(maps.Keys(opts.AllowedExtensions)), ", ")))
				continue
			}
			// Check for duplicate filenames if requested.
			if opts.RequireUniqueBasenames {
				base := filepath.Base(resolved)
				if existing, ok := seenBasenames[base]; ok {
					errs = append(errs, fmt.Errorf("duplicate %s basename %q (from %q and %q)", entityType, base, existing, *baseItem.Path))
					continue
				}
				seenBasenames[base] = *baseItem.Path
			}
			PT(&entity).SetBaseItem(fleet.BaseItem{Path: &resolved})
			result = append(result, entity)
		// Glob -- expand and add files to result.
		case hasPaths:
			if !containsGlobMeta(*baseItem.Paths) {
				errs = append(errs, fmt.Errorf(`%s "paths" %q does not contain glob characters; use "path" for a specific file`, entityType, *baseItem.Paths))
				continue
			}
			expanded, err := expandGlobPattern(*baseItem.Paths, baseDir, entityType, opts)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if len(expanded) == 0 {
				// A missing directory is almost always a typo; treating it as an
				// empty list would delete every existing entity of this type. An
				// existing empty directory is a legitimate placeholder (the
				// `fleetctl new` scaffold globs over .gitkeep-only folders).
				if err := checkGlobBaseDir(*baseItem.Paths, baseDir, entityType, opts.Resolver); err != nil {
					errs = append(errs, err)
					continue
				}
				opts.LogFn("[!] glob pattern %q matched no %s files\n", *baseItem.Paths, entityType)
				continue
			}
			for _, p := range expanded {
				// Check for duplicate filenames if requested.
				if opts.RequireUniqueBasenames {
					base := filepath.Base(p)
					if existing, ok := seenBasenames[base]; ok {
						errs = append(errs, fmt.Errorf("duplicate %s basename %q (from %q and %q)", entityType, base, existing, *baseItem.Paths))
						continue
					}
					seenBasenames[base] = *baseItem.Paths
				}
				newItem := entity // clone to preserve non-BaseItem fields (e.g. labels)
				PT(&newItem).SetBaseItem(fleet.BaseItem{Path: &p})
				result = append(result, newItem)
			}
		}
	}

	return result, errs
}

func resolveScriptPaths(input []fleet.BaseItem, baseDir string, logFn Logf, resolver *pathResolver) ([]fleet.BaseItem, []error) {
	return expandBaseItems(input, baseDir, "script", GlobExpandOptions{
		AllowedExtensions:      allowedScriptExtensions,
		RequireUniqueBasenames: true,
		RequireFileReference:   true,
		RequireExtensionOnPath: true,
		LogFn:                  logFn,
		Resolver:               resolver,
	})
}

func parseLabels(top map[string]json.RawMessage, result *GitOps, baseDir string, logFn Logf, filePath string, multiError *multierror.Error) *multierror.Error {
	labelsRaw, ok := top["labels"]

	// This shouldn't happen as we check for the property earlier,
	// but better safe than sorry.
	if !ok {
		return multiError
	}

	var labels []Label
	if err := json.Unmarshal(labelsRaw, &labels); err != nil {
		return multierror.Append(multiError, MaybeParseTypeError(filePath, []string{"labels"}, err))
	}
	var errs []error
	if labels, errs = expandBaseItems(labels, baseDir, "label", GlobExpandOptions{
		LogFn:    logFn,
		Resolver: result.resolver,
	}); len(errs) > 0 {
		multiError = multierror.Append(multiError, errs...)
	}
	// Validate unknown keys in labels section.
	multiError = multierror.Append(multiError, validateRawKeys(labelsRaw, reflect.TypeFor[[]Label](), filePath, []string{"labels"})...)
	for _, item := range labels {
		if item.Path == nil {
			result.Labels = append(result.Labels, &item.LabelSpec)
		} else {
			fileBytes, err := os.ReadFile(*item.Path)
			if err != nil {
				multiError = multierror.Append(multiError, fmt.Errorf("failed to read labels file %s: %v", *item.Path, err))
				continue
			}
			// Replace $var and ${var} with env values.
			fileBytes, err = ExpandEnvBytes(fileBytes)
			if err != nil {
				multiError = multierror.Append(
					multiError, fmt.Errorf("failed to expand environment in file %s: %v", *item.Path, err),
				)
			} else {
				var pathLabels []*Label
				if err := YamlUnmarshal(fileBytes, &pathLabels); err != nil {
					multiError = multierror.Append(multiError, MaybeParseTypeError(*item.Path, []string{"labels"}, err))
					continue
				}
				// Validate unknown keys in path-referenced labels file.
				multiError = multierror.Append(multiError, validateYAMLKeys(fileBytes, reflect.TypeFor[[]Label](), *item.Path, []string{"labels"})...)
				for _, pq := range pathLabels {
					pq := pq
					if pq != nil {
						if pq.Path != nil {
							multiError = multierror.Append(
								multiError, fmt.Errorf("nested paths are not supported: %s in %s", *pq.Path, *item.Path),
							)
						} else {
							result.Labels = append(result.Labels, &pq.LabelSpec)
						}
					}
				}
			}
		}
	}
	// Make sure team name is correct and do additional validation
	for _, l := range result.Labels {
		if l.Name == "" {
			multiError = multierror.Append(multiError, errors.New("name is required for each label"))
		}

		// Validate mutually exclusive field combinations per label membership type
		if err := fleet.ValidateLabelMembershipFields(l); err != nil {
			for _, inv := range err.Invalid() {
				multiError = multierror.Append(multiError, fmt.Errorf("%s", inv["reason"]))
			}
		}
		if err := fleet.ValidateLabelFieldLengths(l.Name, l.Description); err != nil {
			for _, inv := range err.Invalid() {
				multiError = multierror.Append(multiError, fmt.Errorf("%s", inv["reason"]))
			}
		}

		// Don't use non-ASCII
		if !isASCII(l.Name) {
			multiError = multierror.Append(multiError, fmt.Errorf("label name must be in ASCII: %s", l.Name))
		}
		// Check that host vitals criteria is valid
		if l.HostVitalsCriteria != nil {
			criteriaJson, err := json.Marshal(l.HostVitalsCriteria)
			if err != nil {
				multiError = multierror.Append(multiError, fmt.Errorf("failed to marshal host vitals criteria for label %s: %v", l.Name, err))
				continue
			}
			label := fleet.Label{
				Name:               l.Name,
				HostVitalsCriteria: ptr.RawMessage(criteriaJson),
			}
			if _, _, err := label.CalculateHostVitalsQuery(); err != nil {
				multiError = multierror.Append(multiError, fmt.Errorf("invalid host vitals criteria for label %s: %v", l.Name, err))
			}
		}
	}
	duplicates := getDuplicateNamesBy(
		result.Labels, func(l *fleet.LabelSpec) string {
			return l.Name
		}, nameCollationKey,
	)
	if len(duplicates) > 0 {
		multiError = multierror.Append(multiError, fmt.Errorf("duplicate label names: %v", duplicates))
	}
	return multiError
}

func parsePolicies(top map[string]json.RawMessage, result *GitOps, baseDir string, logFn Logf, filePath string, multiError *multierror.Error) *multierror.Error {
	parentFilePath := filePath
	policiesRaw, ok := top["policies"]
	if !ok {
		return multierror.Append(multiError, errors.New("'policies' key is required"))
	}
	var policies []Policy
	if err := json.Unmarshal(policiesRaw, &policies); err != nil {
		return multierror.Append(multiError, MaybeParseTypeError(filePath, []string{"policies"}, err))
	}

	for i, policy := range policies {
		if policy.Path == nil && policy.Paths == nil {
			continue
		}
		if policy.LabelsIncludeAny != nil || policy.LabelsExcludeAny != nil {
			multiError = multierror.Append(multiError, fmt.Errorf("%s: policies[%d]: set labels_include_any and labels_exclude_any in the policy file, not on the file reference", filePath, i))
		}
	}

	// make an index of all FMAs by slug
	fmasBySlug := make(map[string]*fleet.MaintainedAppSpec, len(result.Software.FleetMaintainedApps))
	for _, s := range result.Software.FleetMaintainedApps {
		fmasBySlug[s.Slug] = s
	}
	var errs []error
	if policies, errs = expandBaseItems(policies, baseDir, "policy", GlobExpandOptions{
		LogFn:    logFn,
		Resolver: result.resolver,
	}); len(errs) > 0 {
		multiError = multierror.Append(multiError, errs...)
	}

	// map of profile names that is defined in gitops
	definedProfileNames := make(map[string]struct{})

	// cast already parsed controls to it's type
	macOSSettings, ok := result.Controls.MacOSSettings.(fleet.GitOpsMacOSSettings)
	if ok {
		for _, item := range macOSSettings.CustomSettings {
			// each entry has already been expanded so we can expect a single path
			if item.Path == "" {
				multiError = multierror.Append(multiError, errors.New("controls.apple_settings.configuration_profiles[]: path is required for each profile"))
				continue
			}

			if !strings.EqualFold(filepath.Ext(item.Path), ".mobileconfig") {
				// no-op and skip silently
				continue
			}

			// next we need to read the file, parse it and
			fileBytes, err := resolveAndReturnFileBytes(item.Path)
			if err != nil {
				multiError = multierror.Append(multiError, fmt.Errorf("failed to resolve and read file %s: %v", item.Path, err))
				continue
			}

			if err := fleet.ValidateNoSecretsInProfileName(fileBytes); err != nil {
				multiError = multierror.Append(multiError, fmt.Errorf("invalid profile name in file %s: %v", item.Path, err))
				continue
			}

			// Expand variables the way the apply path does before validating (see
			// getProfilesContents); an unexpanded variable inside a <data> element
			// isn't valid base64 and fails to parse. Secrets are guaranteed to be
			// set in the environment by resolveAndUpdateProfilePath.
			expanded, err := ExpandEnvBytesIncludingSecrets(fileBytes)
			if err != nil {
				logFn("[!] skipping profile %s for policy automations: %v\n", item.Path, err)
				continue
			}

			// an explicit name replaces the PayloadDisplayName, as on apply,
			// where it is stored trimmed
			if n := strings.TrimSpace(item.Name); n != "" {
				definedProfileNames[n] = struct{}{}
				continue
			}

			// parse the file into XML .mobileconfig struct and lookup `PayloadDisplayName`
			mc := mobileconfig.Mobileconfig(expanded)
			parsed, err := mc.ParseConfigProfile()
			if err != nil {
				// Best effort: this only feeds the resend_configuration_profile name
				// lookup, profiles are validated for real when they are applied.
				logFn("[!] skipping profile %s for policy automations: %v\n", item.Path, err)
				continue
			}

			definedProfileNames[parsed.PayloadDisplayName] = struct{}{}
		}
	}

	windowsSettings, ok := result.Controls.WindowsSettings.(fleet.GitOpsWindowsSettings)
	if ok {
		for _, item := range windowsSettings.CustomSettings.Value {
			// each entry has already been expanded so we can expect a single path
			if item.Path == "" {
				multiError = multierror.Append(multiError, errors.New("controls.windows_settings.configuration_profiles[]: path is required for each profile"))
				continue
			}

			if !strings.EqualFold(filepath.Ext(item.Path), ".xml") {
				// no-op and skip silently
				continue
			}

			// windows profile names come from the file name without the
			// extension, unless the YAML names the profile
			if n := strings.TrimSpace(item.Name); n != "" {
				definedProfileNames[n] = struct{}{}
				continue
			}
			base := filepath.Base(item.Path)
			definedProfileNames[strings.TrimSuffix(base, filepath.Ext(base))] = struct{}{}
		}
	}

	// Validate unknown keys in policies section.
	multiError = multierror.Append(multiError, validateRawKeys(policiesRaw, reflect.TypeFor[[]Policy](), filePath, []string{"policies"})...)
	for _, item := range policies {
		if item.Path == nil {
			if err := checkPolicyAutomationKeys(parentFilePath, result.TeamName, &item.GitOpsPolicySpec); err != nil {
				multiError = multierror.Append(multiError, err)
				continue
			}
			if errs := parsePolicyInstallSoftware(result.resolver, baseDir, result.TeamName, &item, result.Software.Packages, result.Software.AppStoreApps, fmasBySlug); errs != nil {
				multiError = multierror.Append(multiError, errs...)
				continue
			}
			if err := parsePolicyRunScript(result.resolver, baseDir, parentFilePath, result.TeamName, &item, result.Controls.Scripts); err != nil {
				multiError = multierror.Append(multiError, fmt.Errorf("failed to parse policy run_script %q: %v", item.Name, err))
				continue
			}
			if err := parsePolicyResendConfigurationProfile(parentFilePath, result.TeamName, &item, definedProfileNames); err != nil {
				multiError = multierror.Append(multiError, fmt.Errorf("failed to parse policy resend_configuration_profile %q: %v", item.Name, err))
				continue
			}
			result.Policies = append(result.Policies, &item.GitOpsPolicySpec)
		} else {
			fileBytes, err := os.ReadFile(*item.Path)
			if err != nil {
				multiError = multierror.Append(multiError, fmt.Errorf("failed to read policies file %s: %v", *item.Path, err))
				continue
			}
			// Replace $var and ${var} with env values.
			fileBytes, err = ExpandEnvBytes(fileBytes)
			if err != nil {
				multiError = multierror.Append(
					multiError, fmt.Errorf("failed to expand environment in file %s: %v", *item.Path, err),
				)
			} else {
				var pathPolicies []*Policy
				if err := YamlUnmarshal(fileBytes, &pathPolicies); err != nil {
					multiError = multierror.Append(multiError, MaybeParseTypeError(*item.Path, []string{"policies"}, err))
					continue
				}
				// Validate unknown keys in path-referenced policies file.
				multiError = multierror.Append(multiError, validateYAMLKeys(fileBytes, reflect.TypeFor[[]Policy](), *item.Path, []string{"policies"})...)
				for _, pp := range pathPolicies {
					if pp != nil {
						if pp.Path != nil {
							multiError = multierror.Append(
								multiError, fmt.Errorf("nested paths are not supported: %s in %s", *pp.Path, *item.Path),
							)
						} else {
							if err := checkPolicyAutomationKeys(*item.Path, result.TeamName, &pp.GitOpsPolicySpec); err != nil {
								multiError = multierror.Append(multiError, err)
								continue
							}
							if errs := parsePolicyInstallSoftware(result.resolver, filepath.Dir(*item.Path), result.TeamName, pp, result.Software.Packages, result.Software.AppStoreApps, fmasBySlug); errs != nil {
								multiError = multierror.Append(multiError, errs...)
								continue
							}
							if err := parsePolicyRunScript(result.resolver, filepath.Dir(*item.Path), parentFilePath, result.TeamName, pp, result.Controls.Scripts); err != nil {
								multiError = multierror.Append(multiError, fmt.Errorf("failed to parse policy run_script %q: %v", pp.Name, err))
								continue
							}
							if err := parsePolicyResendConfigurationProfile(parentFilePath, result.TeamName, pp, definedProfileNames); err != nil {
								multiError = multierror.Append(multiError, fmt.Errorf("failed to parse policy resend_configuration_profile %q: %v", pp.Name, err))
								continue
							}
							result.Policies = append(result.Policies, &pp.GitOpsPolicySpec)
						}
					}
				}
			}
		}
	}
	// Make sure team name is correct, and do additional validation
	var patchSlugs []string
	for _, item := range result.Policies {
		item.Name = norm.NFC.String(item.Name)
		// Reconcile the shadow value into the embedded field the apply path reads.
		if item.ContinuousAutomations.Valid {
			item.ContinuousAutomationsEnabled = item.ContinuousAutomations.Value
		}
		if item.ForcePatchKey.Valid {
			item.ForcePatch = item.ForcePatchKey.Value
		}
		if item.Type == "" {
			item.Type = fleet.PolicyTypeDynamic
		}
		if item.Type == fleet.PolicyTypePatch {
			_, slugIsKnownFMA := fmasBySlug[item.FleetMaintainedAppSlug]
			if !slugIsKnownFMA {
				multiError = multierror.Append(
					multiError,
					fmt.Errorf(
						`Couldn't apply "%s": "%s" is specified in the patch policy, but it isn't specified under "software.fleet_maintained_apps."`,
						filepath.Base(parentFilePath),
						item.FleetMaintainedAppSlug,
					),
				)
			}
			if item.FleetMaintainedAppSlug != "" {
				patchSlugs = append(patchSlugs, item.FleetMaintainedAppSlug)
			}
			var patchOptions []string
			if item.ForcePatch {
				patchOptions = append(patchOptions, "force_patch")
			}
			if item.PatchWhenClosed {
				patchOptions = append(patchOptions, "patch_when_closed")
			}
			if item.NotifyBeforePatching {
				patchOptions = append(patchOptions, "notify_before_patching")
			}
			if item.PatchDeadline {
				patchOptions = append(patchOptions, "patch_deadline")
			}
			switch {
			case item.InstallSoftware.Bool || item.InstallSoftware.Other != nil:
				if item.ForcePatchKey.Valid {
					multiError = multierror.Append(multiError, fmt.Errorf(
						`Couldn't apply policy %q: If "force_patch" is set, "install_software" can't be set.`,
						item.Name,
					))
				}
				// Without another option, install_software true or an object means force_patch.
				if len(patchOptions) == 0 {
					item.ForcePatch = true
					patchOptions = []string{"force_patch"}
				}
				if logging.TopicEnabled(logging.DeprecatedFieldTopic) {
					logFn("[!] The \"policies.install_software\" key is deprecated. Use \"policies.%s\" instead.\n", patchOptions[0])
				}
			case item.InstallSoftware.Set && !item.InstallSoftware.IsOther:
				// Reject install_software false together with an option, since false turns patching off.
				if len(patchOptions) == 1 {
					multiError = multierror.Append(multiError, fmt.Errorf(
						`Couldn't apply policy %q: If %q is true, "install_software" can't be set to false.`,
						item.Name, patchOptions[0],
					))
				}
				if logging.TopicEnabled(logging.DeprecatedFieldTopic) {
					logFn("[!] The \"policies.install_software\" key is deprecated.\n")
				}
			}
			if item.PatchWhenClosed || item.NotifyBeforePatching || item.PatchDeadline {
				// Key off the slug suffix because a patch policy's platform field is ignored, the datastore takes the platform from the installer.
				if slugIsKnownFMA && !strings.HasSuffix(item.FleetMaintainedAppSlug, "/darwin") {
					if item.NotifyBeforePatching {
						multiError = multierror.Append(multiError, fmt.Errorf(
							"Couldn't apply policy %q: %w", item.Name, fleet.ErrPolicyNotifyBeforePatchingRequiresMacOS,
						))
					}
					if item.PatchDeadline {
						multiError = multierror.Append(multiError, fmt.Errorf(
							"Couldn't apply policy %q: %w", item.Name, fleet.ErrPolicyPatchDeadlineRequiresMacOS,
						))
					}
				}
				patchOption := "patch_when_closed"
				if item.NotifyBeforePatching {
					patchOption = "notify_before_patching"
				}
				if item.PatchDeadline {
					patchOption = "patch_deadline"
				}
				// Declarative: reject an explicit false instead of letting the datastore silently
				// force it on; auto-set when omitted.
				if item.ContinuousAutomations.Valid && !item.ContinuousAutomations.Value {
					multiError = multierror.Append(multiError, fmt.Errorf(
						`Couldn't apply policy %q: If %q is true, "continuous_automations_enabled" can't be set to false.`, item.Name, patchOption,
					))
				} else {
					item.ContinuousAutomationsEnabled = true
				}
				// Fleet manages the app-open query, so a user pre_install_query on the FMA is rejected.
				if fma, ok := fmasBySlug[item.FleetMaintainedAppSlug]; ok && fma.PreInstallQuery.Path != "" {
					multiError = multierror.Append(multiError, fmt.Errorf(
						`Couldn't apply policy %q: "pre_install_query" can't be set on Fleet-maintained app %q when %q is true; Fleet manages this query.`,
						item.Name, item.FleetMaintainedAppSlug, patchOption,
					))
				}
			}
		}
		if result.TeamName != nil {
			item.Team = *result.TeamName
		} else {
			item.Team = ""
		}
		if item.CalendarEventsEnabled && result.IsNoTeam() {
			multiError = multierror.Append(multiError, fmt.Errorf("calendar events are not supported on policies included in `%s`: %q", filepath.Base(parentFilePath), item.Name))
		}
		if err := item.Verify(); err != nil {
			multiError = multierror.Append(multiError, fmt.Errorf("Couldn't apply policy %q: %w", item.Name, err))
		}
	}
	duplicates := getDuplicateNames(
		result.Policies, func(p *GitOpsPolicySpec) string {
			return p.Name
		},
	)
	if len(duplicates) > 0 {
		multiError = multierror.Append(multiError, fmt.Errorf("duplicate policy names: %v", duplicates))
	}
	for _, slug := range getDuplicateNames(patchSlugs, func(s string) string { return s }) {
		multiError = multierror.Append(multiError, fmt.Errorf(`Couldn't add multiple policies with type "patch" for "fleet_maintained_app_slug": %q.`, slug))
	}
	return multiError
}

// checkPolicyAutomationKeys checks that the policy turns on at most one automation, and that "All fleets" policies only
// turn on webhooks and tickets. The server checks this too; checking here names the file and fails before anything is
// applied.
func checkPolicyAutomationKeys(filePath string, teamName *string, policy *GitOpsPolicySpec) error {
	var keys []string
	for _, k := range []struct {
		on  bool
		key string
	}{
		{policy.InstallSoftware.Bool || (policy.InstallSoftware.IsOther && policy.InstallSoftware.Other != nil), "install_software"},
		{policy.RunScript != nil, "run_script"},
		{strings.TrimSpace(policy.ResendConfigurationProfile) != "", "resend_configuration_profile"},
		{policy.CalendarEventsEnabled, "calendar_events_enabled"},
		{policy.ConditionalAccessEnabled, "conditional_access_enabled"},
		{policy.WebhooksAndTicketsEnabled, "webhooks_and_tickets_enabled"},
	} {
		if k.on {
			keys = append(keys, k.key)
		}
	}
	file := filepath.Base(filePath)
	if len(keys) > 1 {
		return fmt.Errorf("Couldn't apply policy %q in %s: a policy can only have one automation, but it sets %s.",
			policy.Name, file, strings.Join(keys, ", "))
	}
	if teamName == nil && len(keys) == 1 && (keys[0] == "calendar_events_enabled" || keys[0] == "conditional_access_enabled") {
		return fmt.Errorf("Couldn't apply policy %q in %s: %q policies can only have webhooks_and_tickets_enabled, not %s.",
			policy.Name, file, fleet.DisplayNameAllTeams, keys[0])
	}
	return nil
}

func parsePolicyRunScript(resolver *pathResolver, baseDir string, parentFilePath string, teamName *string, policy *Policy, scripts []fleet.BaseItem) error {
	if policy.RunScript == nil {
		policy.ScriptID = ptr.Uint(0) // unset the script
		return nil
	}
	if policy.RunScript != nil && policy.RunScript.Path != "" && teamName == nil {
		return errors.New("run_script can only be set on fleet-level policies")
	}

	if policy.RunScript.Path == "" {
		return errors.New("empty run_script path")
	}

	scriptPath, err := resolver.resolve(baseDir, policy.RunScript.Path)
	if err != nil {
		return err
	}
	if _, err := os.Stat(scriptPath); err != nil {
		return fmt.Errorf("script file does not exist %q: %v", policy.RunScript.Path, err)
	}

	scriptOnTeamFound := false
	for _, script := range scripts {
		if scriptPath == *script.Path {
			scriptOnTeamFound = true
			break
		}
	}
	if !scriptOnTeamFound {
		if *teamName == unassignedTeamName {
			return fmt.Errorf("policy script %s was not defined in controls in %s", scriptPath, filepath.Base(parentFilePath))
		}
		return fmt.Errorf("policy script %s was not defined in controls for %s", scriptPath, *teamName)
	}

	scriptName := filepath.Base(scriptPath)
	policy.RunScriptName = &scriptName

	return nil
}

func parsePolicyResendConfigurationProfile(parentFilePath string, teamName *string, policy *Policy, definedProfiles map[string]struct{}) error {
	if teamName == nil && policy.ResendConfigurationProfile != "" {
		return errors.New("resend_configuration_profile can only be set on fleet-level policies")
	}

	name := strings.TrimSpace(policy.ResendConfigurationProfile)

	// name == "" is unsetting.
	if _, ok := definedProfiles[name]; !ok && name != "" {
		return fmt.Errorf("configuration profile %q was not defined in controls in %s", name, filepath.Base(parentFilePath))
	}

	policy.ResendConfigurationProfile = name

	return nil
}

func parsePolicyInstallSoftware(resolver *pathResolver, baseDir string, teamName *string, policy *Policy, packages []*fleet.SoftwarePackageSpec, appStoreApps []*fleet.TeamSpecAppStoreApp, fmasBySlug map[string]*fleet.MaintainedAppSpec) []error {
	installSoftwareObj := policy.InstallSoftware.Other
	if installSoftwareObj == nil {
		policy.SoftwareTitleID = ptr.Uint(0) // unset the installer
		return nil
	}
	errPrefix := fmt.Sprintf("failed to parse policy install_software %q: ", policy.Name)
	wrapErr := func(err error) error {
		return fmt.Errorf("%s%w", errPrefix, err)
	}
	wrapErrs := func(err error) []error {
		return []error{wrapErr(err)}
	}

	hasPath := installSoftwareObj.PackagePath != ""
	hasAppStore := installSoftwareObj.AppStoreID != ""
	hasFMA := installSoftwareObj.FleetMaintainedAppSlug != ""
	hasHash := installSoftwareObj.HashSHA256 != ""

	if (hasPath || hasAppStore || hasHash || hasFMA) && teamName == nil {
		return wrapErrs(errors.New("install_software can only be set on fleet-level policies"))
	}
	if !hasPath && !hasAppStore && !hasHash && !hasFMA {
		return wrapErrs(errors.New("install_software must include either a package_path, an app_store_id, a hash_sha256 or a fleet_maintained_app_slug"))
	}
	// All four selectors are mutually exclusive. package_path and hash_sha256
	// is the combo admins actually reach for (trying to sub-select a package
	// inside a multi-package YAML), so when it's the ONLY conflict we surface
	// a specific, teaching message. Any other multi-selector combination (or
	// three+ selectors including path+hash) gets the generic "pick one" hint,
	// because a targeted message would leave the extra selector unaddressed.
	setCount := 0
	for _, s := range []string{
		installSoftwareObj.PackagePath,
		installSoftwareObj.AppStoreID,
		installSoftwareObj.HashSHA256,
		installSoftwareObj.FleetMaintainedAppSlug,
	} {
		if s != "" {
			setCount++
		}
	}
	if setCount > 1 {
		if setCount == 2 && hasPath && hasHash {
			return wrapErrs(errors.New("install_software.package_path and install_software.hash_sha256 are alternatives. Use hash_sha256 alone to pin a package by hash, or split the multi-package YAML into single-package YAML files and use package_path."))
		}
		return wrapErrs(errors.New("install_software must have only one of package_path, app_store_id, hash_sha256, or fleet_maintained_app_slug"))
	}

	var errs []error
	if installSoftwareObj.PackagePath != "" {
		packagePath, err := resolver.resolve(baseDir, installSoftwareObj.PackagePath)
		if err != nil {
			return wrapErrs(err)
		}
		fileBytes, err := os.ReadFile(packagePath)
		if err != nil {
			return wrapErrs(fmt.Errorf("failed to read install_software.package_path file %q: %v", installSoftwareObj.PackagePath, err))
		}
		// Replace $var and ${var} with env values.
		fileBytes, err = ExpandEnvBytes(fileBytes)
		if err != nil {
			return wrapErrs(fmt.Errorf("failed to expand environment in file %q: %v", installSoftwareObj.PackagePath, err))
		}
		var policyInstallSoftwareSpec fleet.SoftwarePackageSpec
		var multiplePackages []fleet.SoftwarePackageSpec
		var singlePackage map[string]any
		if err := YamlUnmarshal(fileBytes, &multiplePackages); err != nil {
			if err := YamlUnmarshal(fileBytes, &singlePackage); err == nil {
				return []error{fmt.Errorf("install_software.package_path: The single package format in %q is not available anymore. What to use instead: %s", installSoftwareObj.PackagePath, removednames.GuideURL)}
			}
			return wrapErrs(fmt.Errorf("file %q does not contain a valid software package definition", installSoftwareObj.PackagePath))
		}
		if multiplePackages != nil && len(multiplePackages) == 0 {
			return wrapErrs(fmt.Errorf("file %q does not contain a valid software package definition", installSoftwareObj.PackagePath))
		}

		errs = append(errs, validateYAMLKeys(fileBytes, reflect.TypeFor[[]fleet.SoftwarePackageSpec](), installSoftwareObj.PackagePath, []string{"software", "packages"})...)

		if len(multiplePackages) > 1 {
			return wrapErrs(fmt.Errorf("file %q contains multiple packages; use install_software.hash_sha256 to select one, or split the packages into single-package YAML files", installSoftwareObj.PackagePath))
		}
		if len(multiplePackages) == 1 {
			policyInstallSoftwareSpec = multiplePackages[0]
		}
		installerOnTeamFound := false
		for _, pkg := range packages {
			if (pkg.URL != "" && pkg.URL == policyInstallSoftwareSpec.URL) || (pkg.SHA256 != "" && pkg.SHA256 == policyInstallSoftwareSpec.SHA256) {
				installerOnTeamFound = true
				break
			}
		}
		if !installerOnTeamFound {
			if policyInstallSoftwareSpec.URL != "" {
				errs = append(errs, wrapErr(fmt.Errorf("install_software.package_path URL %s not found on fleet: %s", policyInstallSoftwareSpec.URL, installSoftwareObj.PackagePath)))
			} else {
				errs = append(errs, wrapErr(fmt.Errorf("install_software.package_path SHA256 %s not found on fleet: %s", policyInstallSoftwareSpec.SHA256, installSoftwareObj.PackagePath)))
			}
			return errs
		}

		policy.InstallSoftwareURL = policyInstallSoftwareSpec.URL
		policy.InstallSoftware.Other.HashSHA256 = policyInstallSoftwareSpec.SHA256
	}

	// Bare hash_sha256: resolve by searching the team's packages. Used when the
	// title has multiple packages and the admin pins one by its file fingerprint
	// rather than pointing at a single-package YAML.
	if installSoftwareObj.HashSHA256 != "" && installSoftwareObj.PackagePath == "" {
		matched := false
		for _, pkg := range packages {
			if pkg.SHA256 != "" && pkg.SHA256 == installSoftwareObj.HashSHA256 {
				policy.InstallSoftwareURL = pkg.URL
				matched = true
				break
			}
		}
		if !matched {
			errs = append(errs, wrapErr(fmt.Errorf("install_software.hash_sha256 %s not found on fleet", installSoftwareObj.HashSHA256)))
		}
	}

	if policy.InstallSoftware.Other.AppStoreID != "" {
		appOnTeamFound := false
		for _, app := range appStoreApps {
			if app.AppStoreID == policy.InstallSoftware.Other.AppStoreID ||
				(app.Platform == string(fleet.WindowsPlatform) && strings.EqualFold(app.AppStoreID, policy.InstallSoftware.Other.AppStoreID)) {
				policy.InstallSoftware.Other.AppStoreID = app.AppStoreID
				appOnTeamFound = true
				break
			}
		}
		if !appOnTeamFound {
			errs = append(errs, wrapErr(fmt.Errorf("install_software.app_store_id %s not found on fleet %s", policy.InstallSoftware.Other.AppStoreID, *teamName)))
		}
	}

	if installSoftwareObj.FleetMaintainedAppSlug != "" {
		if _, ok := fmasBySlug[installSoftwareObj.FleetMaintainedAppSlug]; !ok {
			errs = append(errs, wrapErr(fmt.Errorf("install_software.fleet_maintained_app_slug %q not found in software.fleet_maintained_apps for fleet %s", installSoftwareObj.FleetMaintainedAppSlug, *teamName)))
		}
		policy.InstallSoftware.Other.FleetMaintainedAppSlug = installSoftwareObj.FleetMaintainedAppSlug
	}

	return errs
}

func validateReport(r *fleet.QuerySpec, filePath string, itemPath string) error {
	if r.Name == "" {
		return fmt.Errorf("`name` is required for each report in %s at %s", filepath.Base(filePath), itemPath)
	}
	if r.Query == "" {
		return fmt.Errorf("`query` is required for each report in %s at %s", filepath.Base(filePath), itemPath)
	}
	if !isASCII(r.Name) {
		return fmt.Errorf("`name` must be in ASCII: %s in %s at %s", r.Name, filepath.Base(filePath), itemPath)
	}
	return nil
}

func parseReports(top map[string]json.RawMessage, result *GitOps, baseDir string, logFn Logf, filePath string, multiError *multierror.Error) *multierror.Error {
	reportsRaw, ok := top["reports"]
	if result.IsNoTeam() {
		if ok {
			logFn("[!] 'reports' is not supported in %s. This key will be ignored.\n", filepath.Base(filePath))
		}
		return multiError
	} else if !ok {
		return multierror.Append(multiError, errors.New("'reports' key is required"))
	}
	var queries []Query
	if err := json.Unmarshal(reportsRaw, &queries); err != nil {
		return multierror.Append(multiError, MaybeParseTypeError(filePath, []string{"reports"}, err))
	}
	var errs []error
	if queries, errs = expandBaseItems(queries, baseDir, "report", GlobExpandOptions{
		LogFn:    logFn,
		Resolver: result.resolver,
	}); len(errs) > 0 {
		multiError = multierror.Append(multiError, errs...)
	}

	// Validate unknown keys in reports section.
	multiError = multierror.Append(multiError, validateRawKeys(reportsRaw, reflect.TypeFor[[]Query](), filePath, []string{"reports"})...)
	for i, item := range queries {
		if item.Path == nil {
			if err := validateReport(&item.QuerySpec, filePath, fmt.Sprintf("reports[%d]", i)); err != nil {
				multiError = multierror.Append(multiError, err)
				continue
			}
			item.QuerySpec.TeamName = ptr.ValOrZero(result.TeamName)
			result.Queries = append(result.Queries, &item.QuerySpec)
		} else {
			fileBytes, err := os.ReadFile(*item.Path)
			if err != nil {
				multiError = multierror.Append(multiError, fmt.Errorf("failed to read reports file %s: %v", *item.Path, err))
				continue
			}
			// Replace $var and ${var} with env values.
			fileBytes, err = ExpandEnvBytes(fileBytes)
			if err != nil {
				multiError = multierror.Append(
					multiError, fmt.Errorf("failed to expand environment in file %s: %v", *item.Path, err),
				)
			} else {
				var pathQueries []*Query
				if err := YamlUnmarshal(fileBytes, &pathQueries); err != nil {
					multiError = multierror.Append(multiError, MaybeParseTypeError(*item.Path, []string{"reports"}, err))
					continue
				}
				// Validate unknown keys in path-referenced reports file.
				multiError = multierror.Append(multiError, validateYAMLKeys(fileBytes, reflect.TypeFor[[]Query](), *item.Path, []string{"reports"})...)
				for i, pq := range pathQueries {
					if pq != nil {
						if pq.Path != nil {
							multiError = multierror.Append(
								multiError, fmt.Errorf("nested paths are not supported: %s in %s", *pq.Path, *item.Path),
							)
						} else {
							if err := validateReport(&pq.QuerySpec, *item.Path, fmt.Sprintf("reports[%d]", i)); err != nil {
								multiError = multierror.Append(multiError, err)
								continue
							}
							pq.QuerySpec.TeamName = ptr.ValOrZero(result.TeamName)
							result.Queries = append(result.Queries, &pq.QuerySpec)
						}
					}
				}
			}
		}
	}
	duplicates := getDuplicateNamesBy(
		result.Queries, func(q *fleet.QuerySpec) string {
			return q.Name
		}, nameCollationKey,
	)
	if len(duplicates) > 0 {
		multiError = multierror.Append(multiError, fmt.Errorf("duplicate report names: %v", duplicates))
	}
	return multiError
}

var validSHA256Value = regexp.MustCompile(`\b[a-f0-9]{64}\b`)

// validateAppStoreApp validates a single app_store_apps entry and resolves its
// icon/configuration asset paths relative to resolveDir (the team file's
// directory for inline entries, or the referenced file's directory when the
// entry came from a "path"/"paths" reference).
func validateAppStoreApp(resolver *pathResolver, item fleet.TeamSpecAppStoreApp, resolveDir string) (fleet.TeamSpecAppStoreApp, error) {
	if item.AppStoreID == "" {
		return item, errors.New("software app store id required")
	}
	if item.Platform == "" && msstore.LooksLikeStoreID(item.AppStoreID) {
		return item, errors.New(fleet.GitOpsAppStoreAppError(item.AppStoreID, "platform is required for Microsoft Store apps."))
	}

	if len(item.Versions) > 0 {
		if item.SelfService || len(item.LabelsIncludeAny) > 0 || len(item.LabelsExcludeAny) > 0 || len(item.LabelsIncludeAll) > 0 ||
			item.Categories != nil || item.Configuration.Path != "" ||
			item.AutoUpdateEnabled != nil || item.AutoUpdateStartTime != nil || item.AutoUpdateEndTime != nil ||
			item.InstallScript.Path != "" || item.UninstallScript.Path != "" || item.PreInstallQuery.Path != "" || item.PostInstallScript.Path != "" {
			return item, fmt.Errorf("Couldn't add software (%q). self_service, labels, categories, configuration, auto-update settings, scripts, and queries can be specified only in each version when the app has versions.", item.AppStoreID)
		}
		if len(item.Versions) > fleet.MaxAppStoreAppVersions {
			return item, fmt.Errorf("Couldn't add software (%q). An app can have at most %d versions.", item.AppStoreID, fleet.MaxAppStoreAppVersions)
		}
		if item.Platform == string(fleet.MacOSPlatform) && len(item.Versions) > 1 {
			return item, fmt.Errorf("Couldn't add software (%q). macOS App Store apps can have only one version.", item.AppStoreID)
		}
	}

	// Validate the version names of the app
	var versionNames []string
	for i, version := range item.Versions {
		name := strings.TrimSpace(version.Name)
		if name == "" {
			return item, fmt.Errorf("Couldn't add software (%q). Version %d is missing a name.", item.AppStoreID, i+1)
		}
		if utf8.RuneCountInString(name) > fleet.MaxAppStoreAppVersionNameLength {
			return item, fmt.Errorf("Couldn't add software (%q). The version name %q can't be longer than %d characters.", item.AppStoreID, name, fleet.MaxAppStoreAppVersionNameLength)
		}
		if slices.ContainsFunc(versionNames, func(versionName string) bool {
			return strings.EqualFold(versionName, name)
		}) {
			return item, fmt.Errorf("Couldn't add software (%q). More than one version is named %q.", item.AppStoreID, name)
		}
		versionNames = append(versionNames, name)
	}

	for _, version := range item.ListVersions() {
		var count int
		for _, set := range [][]string{version.LabelsExcludeAny, version.LabelsIncludeAny, version.LabelsIncludeAll} {
			if len(set) > 0 {
				count++
			}
		}
		if count > 1 {
			var versionSuffix string
			if version.Name != "" {
				versionSuffix = fmt.Sprintf(" version %q", version.Name)
			}
			return item, fmt.Errorf(`only one of "labels_include_all", "labels_exclude_any" or "labels_include_any" can be specified for app store app %q%s`, item.AppStoreID, versionSuffix)
		}
	}

	if item.Platform == string(fleet.WindowsPlatform) {
		if item.Location != "" {
			return item, errors.New(fleet.GitOpsAppStoreAppError(item.AppStoreID, "location isn't supported for Microsoft Store apps."))
		}
		for _, version := range item.ListVersions() {
			if version.Configuration.Path != "" {
				return item, errors.New(fleet.GitOpsAppStoreAppError(item.AppStoreID, "Microsoft Store apps don't support configurations."))
			}
		}
	}

	// Validate display_name length (matches database VARCHAR(255))
	if utf8.RuneCountInString(item.DisplayName) > 255 {
		return item, fmt.Errorf("app_store_id %q display_name is too long (max 255 characters)", item.AppStoreID)
	}

	return item.ResolvePaths(resolver.from(resolveDir))
}

func validateAppStoreAppScripts(result *GitOps, item fleet.TeamSpecAppStoreApp) []error {
	platform := fleet.InstallableDevicePlatform(item.Platform)
	if platform == "" {
		platform = fleet.MacOSPlatform
	}
	var errs []error
	for _, version := range item.ListVersions() {
		for _, asset := range []struct {
			field string
			path  string
		}{
			{"install_script", version.InstallScript.Path},
			{"uninstall_script", version.UninstallScript.Path},
			{"pre_install_query", version.PreInstallQuery.Path},
			{"post_install_script", version.PostInstallScript.Path},
		} {
			if asset.path == "" {
				continue
			}
			switch {
			case platform == fleet.WindowsPlatform:
			case platform.SupportsAppStoreApps():
				errs = append(errs, errors.New(fleet.GitOpsAppStoreAppError(item.AppStoreID,
					fleet.AppStoreAppScriptFieldUnsupportedMessage(asset.field, platform, true))))
				continue
			default:
				// The batch rejects unknown platforms.
				continue
			}
			content, err := os.ReadFile(asset.path)
			if err != nil {
				errs = append(errs, errors.New(fleet.GitOpsAppStoreAppError(item.AppStoreID,
					fmt.Sprintf("Unable to read %s file %s.", asset.field, asset.path))))
				continue
			}
			// Like packages, only scripts are scanned for secrets.
			if asset.field == "pre_install_query" {
				continue
			}
			if err := LookupEnvSecrets(string(content), result.FleetSecrets); err != nil {
				errs = append(errs, errors.New(fleet.GitOpsAppStoreAppError(item.AppStoreID,
					fmt.Sprintf("failed to lookup environment secrets for %s: %v", asset.path, err))))
			}
		}
	}
	return errs
}

// validateFleetMaintainedApp validates a single fleet_maintained_apps entry and
// resolves its icon/script/query asset paths relative to resolveDir (the team
// file's directory for inline entries, or the referenced file's directory when
// the entry came from a "path"/"paths" reference).
func validateFleetMaintainedApp(resolver *pathResolver, spec fleet.MaintainedAppSpec, resolveDir string) (fleet.MaintainedAppSpec, error) {
	if spec.Slug == "" {
		return spec, errors.New("fleet maintained app slug is required")
	}

	var count int
	for _, set := range [][]string{spec.LabelsExcludeAny, spec.LabelsIncludeAny, spec.LabelsIncludeAll} {
		if len(set) > 0 {
			count++
		}
	}
	if count > 1 {
		return spec, fmt.Errorf(`only one of "labels_include_all", "labels_exclude_any" or "labels_include_any" can be specified for fleet maintained app %q`, spec.Slug)
	}

	// Validate display_name length (matches database VARCHAR(255))
	if utf8.RuneCountInString(spec.DisplayName) > 255 {
		return spec, fmt.Errorf("fleet maintained app %q display_name is too long (max 255 characters)", spec.Slug)
	}

	return spec.ResolveSoftwarePackagePaths(resolver.from(resolveDir))
}

// gatherFleetMaintainedAppSecrets scans a fleet_maintained_apps entry's scripts
// for $FLEET_SECRET_* references so they can be validated/expanded later.
func gatherFleetMaintainedAppSecrets(result *GitOps, spec fleet.MaintainedAppSpec) error {
	for _, scriptPath := range []string{spec.InstallScript.Path, spec.PostInstallScript.Path, spec.UninstallScript.Path} {
		if scriptPath == "" {
			continue
		}
		if err := gatherFileSecrets(result, scriptPath); err != nil {
			return err
		}
	}
	return nil
}

// fieldsBesideFileReference reports entries that set "path" or "paths" alongside
// other keys, which the referenced file would silently override.
func fieldsBesideFileReference(entries []map[string]json.RawMessage, entityType string) []error {
	var errs []error
	for _, entry := range entries {
		refKey := "path"
		ref, ok := entry[refKey]
		if !ok {
			refKey = "paths"
			if ref, ok = entry[refKey]; !ok {
				continue
			}
		}
		extra := make([]string, 0, len(entry))
		for k := range entry {
			if k != "path" && k != "paths" {
				extra = append(extra, k)
			}
		}
		if len(extra) > 0 {
			slices.Sort(extra)
			errs = append(errs, fmt.Errorf("%s entry %q %s cannot set other fields: %s",
				entityType, refKey, ref, strings.Join(extra, ", ")))
		}
	}
	return errs
}

func parseSoftware(top map[string]json.RawMessage, result *GitOps, baseDir string, logFn Logf, filePath string, options GitOpsOptions, multiError *multierror.Error) *multierror.Error {
	softwareRaw, ok := top["software"]
	if ok {
		result.SoftwarePresent = true
	}
	if result.global() {
		if ok && string(softwareRaw) != "null" {
			return multierror.Append(multiError, errors.New("'software' cannot be set on global file"))
		}
	} else if !ok {
		// Software key is absent. If we have synthetic server-side data for this
		// team (because software is excepted from GitOps), inject it so that
		// policy install_software and patch policy references can be validated.
		// SoftwarePresent remains false so downstream exception enforcement works.
		if result.TeamName != nil && options.SyntheticSoftwareByTeam != nil {
			if synthetic, hasSynthetic := options.SyntheticSoftwareByTeam[*result.TeamName]; hasSynthetic {
				softwareRaw = synthetic
				ok = true // allow processing below
			}
		}
		if !ok {
			return multiError
		}
	}
	var software Software
	// Raw keys tell an absent field from one set to its zero value; the typed structs can't.
	var rawSoftware struct {
		AppStoreApps        []map[string]json.RawMessage `json:"app_store_apps"`
		FleetMaintainedApps []map[string]json.RawMessage `json:"fleet_maintained_apps"`
	}
	if len(softwareRaw) > 0 {
		if err := json.Unmarshal(softwareRaw, &software); err != nil {
			return multierror.Append(multiError, MaybeParseTypeError(filePath, []string{"software"}, err))
		}
		// Cannot fail: the typed unmarshal above already rejected any shape this would.
		_ = json.Unmarshal(softwareRaw, &rawSoftware)
		// Validate unknown keys in software section.
		multiError = multierror.Append(multiError, validateRawKeys(softwareRaw, reflect.TypeFor[Software](), filePath, []string{"software"})...)
		multiError = multierror.Append(multiError, fieldsBesideFileReference(rawSoftware.AppStoreApps, "app_store_app")...)
		multiError = multierror.Append(multiError, fieldsBesideFileReference(rawSoftware.FleetMaintainedApps, "fleet_maintained_app")...)
	}
	if raw := software.PatchDeadlineSettings; raw != nil {
		days, tm, err := fleet.ValidatePatchDeadlineSettings(raw.Days, raw.Time)
		if err != nil {
			multiError = multierror.Append(multiError, err)
		} else {
			result.Software.PatchDeadlineSettings = &GitOpsPatchDeadlineSettings{Days: days, Time: tm}
		}
	}

	var pathErrs []error
	if software.AppStoreApps, pathErrs = expandBaseItems(software.AppStoreApps, baseDir, "app_store_app", GlobExpandOptions{
		LogFn:    logFn,
		Resolver: result.resolver,
	}); len(pathErrs) > 0 {
		multiError = multierror.Append(multiError, pathErrs...)
	}
	for _, item := range software.AppStoreApps {
		if item.Path == nil {
			resolved, err := validateAppStoreApp(result.resolver, item.TeamSpecAppStoreApp, baseDir)
			if err != nil {
				multiError = multierror.Append(multiError, err)
				continue
			}
			if errs := validateAppStoreAppScripts(result, resolved); len(errs) > 0 {
				multiError = multierror.Append(multiError, errs...)
				continue
			}
			result.Software.AppStoreApps = append(result.Software.AppStoreApps, &resolved)
			continue
		}

		fileBytes, err := os.ReadFile(*item.Path)
		if err != nil {
			multiError = multierror.Append(multiError, fmt.Errorf("failed to read app_store_apps file %s: %v", *item.Path, err))
			continue
		}
		// Replace $var and ${var} with env values.
		if fileBytes, err = ExpandEnvBytes(fileBytes); err != nil {
			multiError = multierror.Append(multiError, fmt.Errorf("failed to expand environment in file %s: %v", *item.Path, err))
			continue
		}
		var pathApps []*AppStoreApp
		if err := YamlUnmarshal(fileBytes, &pathApps); err != nil {
			multiError = multierror.Append(multiError, MaybeParseTypeError(*item.Path, []string{"software", "app_store_apps"}, err))
			continue
		}
		// Validate unknown keys in path-referenced app_store_apps file.
		multiError = multierror.Append(multiError, validateYAMLKeys(fileBytes, reflect.TypeFor[[]AppStoreApp](), *item.Path, []string{"software", "app_store_apps"})...)
		for _, pa := range pathApps {
			if pa == nil {
				continue
			}
			if nested := cmp.Or(pa.Path, pa.Paths); nested != nil {
				multiError = multierror.Append(multiError, fmt.Errorf("nested paths are not supported: %s in %s", *nested, *item.Path))
				continue
			}
			resolved, err := validateAppStoreApp(result.resolver, pa.TeamSpecAppStoreApp, filepath.Dir(*item.Path))
			if err != nil {
				multiError = multierror.Append(multiError, err)
				continue
			}
			if errs := validateAppStoreAppScripts(result, resolved); len(errs) > 0 {
				multiError = multierror.Append(multiError, errs...)
				continue
			}
			result.Software.AppStoreApps = append(result.Software.AppStoreApps, &resolved)
		}
	}

	// Without versions, two entries for one app and platform would both get the default version name.
	type appStoreAppKey struct{ id, platform string }
	seenAppStoreApps := make(map[appStoreAppKey]struct{}, len(result.Software.AppStoreApps))
	for _, app := range result.Software.AppStoreApps {
		if len(app.Versions) > 0 {
			continue
		}
		key := appStoreAppKey{app.AppStoreID, strings.ToLower(app.Platform)}
		if _, ok := seenAppStoreApps[key]; ok {
			multiError = multierror.Append(multiError, fmt.Errorf("Couldn't add software (%q). The app is listed more than once for platform %q. List it once, or use versions to add more than one version.", app.AppStoreID, app.Platform))
			continue
		}
		seenAppStoreApps[key] = struct{}{}
	}

	if software.FleetMaintainedApps, pathErrs = expandBaseItems(software.FleetMaintainedApps, baseDir, "fleet_maintained_app", GlobExpandOptions{
		LogFn:    logFn,
		Resolver: result.resolver,
	}); len(pathErrs) > 0 {
		multiError = multierror.Append(multiError, pathErrs...)
	}
	for _, item := range software.FleetMaintainedApps {
		if item.Path == nil {
			resolved, err := validateFleetMaintainedApp(result.resolver, item.MaintainedAppSpec, baseDir)
			if err != nil {
				multiError = multierror.Append(multiError, err)
				continue
			}
			if err := gatherFleetMaintainedAppSecrets(result, resolved); err != nil {
				multiError = multierror.Append(multiError, err)
				continue
			}
			result.Software.FleetMaintainedApps = append(result.Software.FleetMaintainedApps, &resolved)
			continue
		}

		fileBytes, err := os.ReadFile(*item.Path)
		if err != nil {
			multiError = multierror.Append(multiError, fmt.Errorf("failed to read fleet_maintained_apps file %s: %v", *item.Path, err))
			continue
		}
		// Replace $var and ${var} with env values.
		if fileBytes, err = ExpandEnvBytes(fileBytes); err != nil {
			multiError = multierror.Append(multiError, fmt.Errorf("failed to expand environment in file %s: %v", *item.Path, err))
			continue
		}
		var pathFMAs []*FleetMaintainedApp
		if err := YamlUnmarshal(fileBytes, &pathFMAs); err != nil {
			multiError = multierror.Append(multiError, MaybeParseTypeError(*item.Path, []string{"software", "fleet_maintained_apps"}, err))
			continue
		}
		// Validate unknown keys in path-referenced fleet_maintained_apps file.
		multiError = multierror.Append(multiError, validateYAMLKeys(fileBytes, reflect.TypeFor[[]FleetMaintainedApp](), *item.Path, []string{"software", "fleet_maintained_apps"})...)
		for _, pf := range pathFMAs {
			if pf == nil {
				continue
			}
			if nested := cmp.Or(pf.Path, pf.Paths); nested != nil {
				multiError = multierror.Append(multiError, fmt.Errorf("nested paths are not supported: %s in %s", *nested, *item.Path))
				continue
			}
			resolved, err := validateFleetMaintainedApp(result.resolver, pf.MaintainedAppSpec, filepath.Dir(*item.Path))
			if err != nil {
				multiError = multierror.Append(multiError, err)
				continue
			}
			if err := gatherFleetMaintainedAppSecrets(result, resolved); err != nil {
				multiError = multierror.Append(multiError, err)
				continue
			}
			result.Software.FleetMaintainedApps = append(result.Software.FleetMaintainedApps, &resolved)
		}
	}
	if duplicates := getDuplicateNames(
		result.Software.FleetMaintainedApps, func(a *fleet.MaintainedAppSpec) string {
			return a.Slug
		},
	); len(duplicates) > 0 {
		multiError = multierror.Append(multiError, fmt.Errorf("duplicate fleet_maintained_apps slugs: %v", duplicates))
	}
	for _, teamLevelPackage := range software.Packages {
		// A single item in Packages can result in multiple SoftwarePackageSpecs being generated
		var softwarePackageSpecs []*fleet.SoftwarePackageSpec
		if teamLevelPackage.Path != nil {
			resolvedPath, err := result.resolver.resolve(baseDir, *teamLevelPackage.Path)
			if err != nil {
				multiError = multierror.Append(multiError, err)
				continue
			}
			fileBytes, err := os.ReadFile(resolvedPath)
			if err != nil {
				multiError = multierror.Append(multiError, fmt.Errorf("failed to read software package file %s: %w", *teamLevelPackage.Path, err))
				continue
			}

			ext := strings.ToLower(filepath.Ext(resolvedPath))
			switch {
			case fleet.IsScriptPackage(ext):
				// Script files: only gather FLEET_SECRET_ variables, don't expand
				// regular env vars (they are shell variables meant for the endpoint).
				if err := gatherFileSecrets(result, resolvedPath); err != nil {
					multiError = multierror.Append(multiError, err)
					continue
				}
				// The script file is the install script; the uninstall/post-install
				// scripts and pre-install query come from the team YAML.
				scriptSpec := fleet.SoftwarePackageSpec{
					ReferencedYamlPath: resolvedPath,
					Icon:               teamLevelPackage.Icon,
					UninstallScript:    teamLevelPackage.UninstallScript,
					PostInstallScript:  teamLevelPackage.PostInstallScript,
					PreInstallQuery:    teamLevelPackage.PreInstallQuery,
				}
				// Resolve icon and script/query paths first; the install script path
				// is set afterward since it's the script file itself.
				scriptSpec, err = scriptSpec.ResolveSoftwarePackagePaths(result.resolver.from(baseDir))
				if err != nil {
					multiError = multierror.Append(multiError, err)
					continue
				}
				scriptSpec.InstallScript.Path = resolvedPath

				scriptSpec, err = teamLevelPackage.HydrateToPackageLevel(scriptSpec, ext)
				if err != nil {
					multiError = multierror.Append(multiError, err)
					continue
				}
				scriptSpec.Configuration.Path, err = resolveSharedConfigurationPath(result.resolver, scriptSpec.Configuration.Path)
				if err != nil {
					multiError = multierror.Append(multiError, err)
					continue
				}
				softwarePackageSpecs = append(softwarePackageSpecs, &scriptSpec)

			case ext == ".yml" || ext == ".yaml":
				// Replace $var and ${var} with env values in YAML files only.
				fileBytes, err = ExpandEnvBytes(fileBytes)
				if err != nil {
					multiError = multierror.Append(multiError, fmt.Errorf("failed to expand environment in file %s: %w", *teamLevelPackage.Path, err))
					continue
				}

				var singlePackage map[string]any
				listErr := YamlUnmarshal(fileBytes, &softwarePackageSpecs)
				if listErr == nil {
					multiError = multierror.Append(multiError, validateYAMLKeys(fileBytes, reflect.TypeFor[[]fleet.SoftwarePackageSpec](), *teamLevelPackage.Path, []string{"software", "packages"})...)
				} else if err := YamlUnmarshal(fileBytes, &singlePackage); err == nil {
					multiError = multierror.Append(multiError, fmt.Errorf("The single package format in %q is not available anymore. What to use instead: %s", *teamLevelPackage.Path, removednames.GuideURL))
					continue
				} else {
					// couldn't unmarshal as a list or a single object
					multiError = multierror.Append(multiError, MaybeParseTypeError(*teamLevelPackage.Path, []string{"software", "packages"}, listErr))
					continue
				}

				// Collect the packages that validate and hydrate, dropping any that fail.
				multiple := len(softwarePackageSpecs) > 1
				// This label rule is at the fleet level, so check it once here rather than per package.
				if multiple && (len(teamLevelPackage.LabelsIncludeAny) > 0 || len(teamLevelPackage.LabelsExcludeAny) > 0 || len(teamLevelPackage.LabelsIncludeAll) > 0) {
					multiError = multierror.Append(multiError, fmt.Errorf(fleet.SoftwareLabelsPackageLevelOnlyMessage, *teamLevelPackage.Path))
				}
				var valid []*fleet.SoftwarePackageSpec
				for _, spec := range softwarePackageSpecs {
					spec.ReferencedYamlPath = resolvedPath
					if err := validatePackageFieldPlacement(teamLevelPackage, spec, multiple); err != nil {
						multiError = multierror.Append(multiError, err)
						continue
					}
					softwarePackageSpec, err := spec.ResolveSoftwarePackagePaths(result.resolver.from(filepath.Dir(resolvedPath)))
					if err != nil {
						multiError = multierror.Append(multiError, err)
						continue
					}
					softwarePackageSpec, err = teamLevelPackage.HydrateToPackageLevel(softwarePackageSpec, ext)
					if err != nil {
						multiError = multierror.Append(multiError, err)
						continue
					}
					softwarePackageSpec.Configuration.Path, err = resolveSharedConfigurationPath(result.resolver, softwarePackageSpec.Configuration.Path)
					if err != nil {
						multiError = multierror.Append(multiError, err)
						continue
					}
					valid = append(valid, &softwarePackageSpec)
				}
				softwarePackageSpecs = valid

			default:
				multiError = multierror.Append(multiError, fmt.Errorf("software package path %s has unsupported extension %q; only .yml, .yaml, .sh, .ps1, or .py files are supported", *teamLevelPackage.Path, ext))
				continue
			}
		} else {
			softwarePackageSpec, err := teamLevelPackage.SoftwarePackageSpec.ResolveSoftwarePackagePaths(result.resolver.from(baseDir))
			if err != nil {
				multiError = multierror.Append(multiError, err)
				continue
			}
			softwarePackageSpecs = append(softwarePackageSpecs, &softwarePackageSpec)
		}

		for i, softwarePackageSpec := range softwarePackageSpecs {
			if softwarePackageSpec.InstallScript.Path != "" {
				if err := gatherFileSecrets(result, softwarePackageSpec.InstallScript.Path); err != nil {
					multiError = multierror.Append(multiError, err)
					continue
				}
			}
			if softwarePackageSpec.PostInstallScript.Path != "" {
				if err := gatherFileSecrets(result, softwarePackageSpec.PostInstallScript.Path); err != nil {
					multiError = multierror.Append(multiError, err)
					continue
				}
			}
			if softwarePackageSpec.UninstallScript.Path != "" {
				if err := gatherFileSecrets(result, softwarePackageSpec.UninstallScript.Path); err != nil {
					multiError = multierror.Append(multiError, err)
					continue
				}
			}

			var count int
			for _, set := range [][]string{softwarePackageSpec.LabelsExcludeAny, softwarePackageSpec.LabelsIncludeAny, softwarePackageSpec.LabelsIncludeAll} {
				if len(set) > 0 {
					count++
				}
			}
			if count > 1 {
				multiError = multierror.Append(multiError, fmt.Errorf(`only one of "labels_include_all", "labels_exclude_any" or "labels_include_any" can be specified for software URL %q`, softwarePackageSpec.URL))
				continue
			}

			if softwarePackageSpec.SHA256 != "" && !validSHA256Value.MatchString(softwarePackageSpec.SHA256) {
				multiError = multierror.Append(multiError, fmt.Errorf("hash_sha256 value %q must be a valid lower-case hex-encoded (64-character) SHA-256 hash value", softwarePackageSpec.SHA256))
				continue
			}
			// Script packages from path don't require URL or hash_sha256
			isScriptPackageFromPath := fleet.IsScriptPackage(filepath.Ext(softwarePackageSpec.ReferencedYamlPath))
			if !isScriptPackageFromPath && softwarePackageSpec.SHA256 == "" && softwarePackageSpec.URL == "" {
				errorMessage := "at least one of hash_sha256 or url is required for each software package"
				if softwarePackageSpec.ReferencedYamlPath != "" {
					errorMessage += fmt.Sprintf("; missing in %s", softwarePackageSpec.ReferencedYamlPath)
				}
				if len(softwarePackageSpecs) > 1 {
					errorMessage += fmt.Sprintf(", list item #%d", i+1)
				}

				multiError = multierror.Append(multiError, errors.New(errorMessage))
				continue
			}

			// Skip URL-related validations for script packages from path
			if !isScriptPackageFromPath {
				if len(softwarePackageSpec.URL) > fleet.SoftwareInstallerURLMaxLength {
					multiError = multierror.Append(multiError, fmt.Errorf("software URL %q is too long, must be %d characters or less", softwarePackageSpec.URL, fleet.SoftwareInstallerURLMaxLength))
					continue
				}
				parsedUrl, err := url.Parse(softwarePackageSpec.URL)
				if err != nil {
					multiError = multierror.Append(multiError, fmt.Errorf("software URL %s is not a valid URL", softwarePackageSpec.URL))
					continue
				}
				if softwarePackageSpec.InstallScript.Path == "" || softwarePackageSpec.UninstallScript.Path == "" {
					// URL checks won't catch everything, but might as well include a lightweight check here to fail fast if it's
					// certain that the package will fail later.
					if strings.HasSuffix(parsedUrl.Path, ".exe") {
						multiError = multierror.Append(multiError, fmt.Errorf("software URL %s refers to an .exe package, which requires both install_script and uninstall_script", softwarePackageSpec.URL))
						continue
					} else if strings.HasSuffix(parsedUrl.Path, ".tar.gz") || strings.HasSuffix(parsedUrl.Path, ".tgz") {
						multiError = multierror.Append(multiError, fmt.Errorf("software URL %s refers to a .tar.gz archive, which requires both install_script and uninstall_script", softwarePackageSpec.URL))
						continue
					}
				}
			}

			// Validate display_name length (matches database VARCHAR(255))
			if utf8.RuneCountInString(softwarePackageSpec.DisplayName) > 255 {
				multiError = multierror.Append(multiError, fmt.Errorf("software package %q display_name is too long (max 255 characters)", softwarePackageSpec.URL))
				continue
			}

			result.Software.Packages = append(result.Software.Packages, softwarePackageSpec)
		}
	}

	return multiError
}

// resolveSharedConfigurationPath resolves a package's configuration path after HydrateToPackageLevel, which may have copied
// it as written from the fleet's YAML file. That one starts from the working directory, unlike other paths.
func resolveSharedConfigurationPath(resolver *pathResolver, path string) (string, error) {
	resolved, err := resolver.resolve("", path)
	if err != nil {
		return "", fmt.Errorf("software.packages configuration.path starts from the directory fleetctl runs in: %w", err)
	}
	return resolved, nil
}

func gatherFileSecrets(result *GitOps, filePath string) error {
	fileBytes, err := os.ReadFile(filePath)
	if err != nil {
		return fmt.Errorf("failed to read file %s: %w", filePath, err)
	}

	err = LookupEnvSecrets(string(fileBytes), result.FleetSecrets)
	if err != nil {
		return fmt.Errorf("failed to lookup environment secrets for %s: %w", filePath, err)
	}

	return nil
}

func getDuplicateNames[T any](slice []T, getComparableString func(T) string) []string {
	return getDuplicateNamesBy(slice, getComparableString, func(name string) string { return name })
}

// getDuplicateNamesBy groups items by key(getName(item)) and reports the first name as written for each group with duplicates.
func getDuplicateNamesBy[T any](slice []T, getName func(T) string, key func(string) string) []string {
	// idx is the position in duplicates, or -1 if the key hasn't been reported yet.
	type entry struct {
		name string
		idx  int
	}
	seen := make(map[string]entry)
	var duplicates []string
	for _, item := range slice {
		name := getName(item)
		k := key(name)
		e, exists := seen[k]
		if !exists {
			seen[k] = entry{name: name, idx: -1}
			continue
		}
		if e.idx == -1 {
			duplicates = append(duplicates, e.name)
			seen[k] = entry{name: e.name, idx: len(duplicates) - 1}
		}
	}
	return duplicates
}

// nameCollationKey matches how MySQL compares label and report names (case-insensitive, trailing spaces ignored), so duplicates fail
// before anything is applied.
func nameCollationKey(name string) string {
	return strings.ToLower(strings.TrimRight(name, " "))
}

func isASCII(s string) bool {
	for _, c := range s {
		if c > unicode.MaxASCII {
			return false
		}
	}
	return true
}
