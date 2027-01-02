package apple_mdm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/profiles"
	"github.com/fleetdm/fleet/v4/server/variables"
	"github.com/micromdm/plist"
)

// ErrUnresolvableAppConfigVar signals that one of the $FLEET_VAR_* tokens
// referenced in a host's managed-app-configuration could not be resolved
// (for example, the host is not linked to an end-user IDP account).
// Callers should treat this as a non-retryable failure for the host —
// retrying without first changing host state will keep failing.
//
// Substitute returns a *UnresolvableAppConfigVarError wrapping this sentinel,
// so callers can:
//   - check with errors.Is(err, ErrUnresolvableAppConfigVar), and
//   - extract the user-facing detail with errors.As(err, &typed) → typed.Detail.
var ErrUnresolvableAppConfigVar = errors.New("apple_mdm: unresolvable Fleet variable in managed app configuration")

// UnresolvableAppConfigVarError carries the unresolved variable name and a
// user-facing detail message. Detail matches the wording configuration-profile
// delivery uses for the same variable so admins see consistent copy across
// surfaces.
type UnresolvableAppConfigVarError struct {
	// FleetVar is the variable name without the $FLEET_VAR_ prefix
	// (e.g. "HOST_END_USER_IDP_DEPARTMENT").
	FleetVar string
	// Detail is the user-facing reason. May be empty for variables that don't
	// have a specific message (the generic sentinel applies).
	Detail string
}

func (e *UnresolvableAppConfigVarError) Error() string {
	if e.Detail != "" {
		return e.Detail
	}
	return fmt.Sprintf("apple_mdm: unresolvable Fleet variable $FLEET_VAR_%s", e.FleetVar)
}

// Is lets `errors.Is(err, ErrUnresolvableAppConfigVar)` keep working for
// callers that just want the sentinel check.
func (e *UnresolvableAppConfigVarError) Is(target error) bool {
	return target == ErrUnresolvableAppConfigVar
}

// fleetVarInErrRe matches the $FLEET_VAR_* token embedded in the error
// returned by SubstituteFleetVarsInAppConfig, so we can name the
// offending variable in the failure reason shown to the admin.
var fleetVarInErrRe = regexp.MustCompile(`\$FLEET_VAR_[A-Z_]+`)

// UnresolvableAppConfigFailureReason builds the user-facing reason surfaced in
// the activity feed and Install Details modal when a managed app configuration
// references a Fleet variable that can't be resolved for the host. Prefers the
// typed per-variable detail (same wording configuration-profile delivery uses)
// and falls back to a generic sentence that names the variable.
func UnresolvableAppConfigFailureReason(err error) string {
	// All current call sites gate on errors.Is(err, …ErrUnresolvableAppConfigVar)
	// before invoking, so err is non-nil in practice. Defensive nil-guard so
	// nilaway can prove this and to keep the helper safe if reused.
	if err == nil {
		return ""
	}
	var typed *UnresolvableAppConfigVarError
	if errors.As(err, &typed) && typed.Detail != "" {
		return typed.Detail
	}
	if v := fleetVarInErrRe.FindString(err.Error()); v != "" {
		return fmt.Sprintf("The app's managed configuration references %s, which Fleet couldn't populate for this host.", v)
	}
	return "The app's managed configuration references a Fleet variable that can't be resolved for this host."
}

// AppConfigSubstitutionHost carries the host context needed to substitute the
// host-scoped $FLEET_VAR_* tokens supported in Apple managed app configuration,
// and $FLEET_HOST_VITAL_<id> custom host vitals. The validator
// (fleet.ValidateAppleAppConfiguration) restricts stored bytes to
// FleetVarsSupportedInAppleAppConfig, so this type only needs to cover that set.
type AppConfigSubstitutionHost struct {
	HostID         uint
	UUID           string
	HardwareSerial string
	Platform       string
}

// SubstituteFleetVarsInAppConfig replaces every supported $FLEET_VAR_* token and $FLEET_HOST_VITAL_<id>
// in config with the resolved value for the given host, returning the
// substituted bytes. End-user IDP fields are looked up via ds; for that
// reason ds must be non-nil whenever the configuration references an IDP
// variable or a custom host vital. Returns ErrUnresolvableAppConfigVar (wrapped) if the host can't
// supply a referenced variable — the caller is responsible for surfacing
// that to the user (typically by failing the install for that host).
func SubstituteFleetVarsInAppConfig(
	ctx context.Context,
	ds fleet.Datastore,
	config []byte,
	host AppConfigSubstitutionHost,
) ([]byte, error) {
	if len(config) == 0 {
		return config, nil
	}
	contents := string(config)
	used := variables.Find(contents)
	hasHostVitals := len(fleet.FindCustomHostVitalIDs(contents)) > 0
	if len(used) == 0 && !hasHostVitals {
		return config, nil
	}

	idpUUIDCache := map[string]uint{}

	for _, name := range used {
		switch fleet.FleetVarName(name) {
		case fleet.FleetVarHostUUID:
			contents = profiles.ReplaceFleetVariableInXML(fleet.FleetVarHostUUIDRegexp, contents, host.UUID)
		case fleet.FleetVarHostHardwareSerial:
			contents = profiles.ReplaceFleetVariableInXML(fleet.FleetVarHostHardwareSerialRegexp, contents, host.HardwareSerial)
		case fleet.FleetVarHostPlatform:
			platform := host.Platform
			if platform == "darwin" {
				platform = "macos"
			}
			contents = profiles.ReplaceFleetVariableInXML(fleet.FleetVarHostPlatformRegexp, contents, platform)
		case fleet.FleetVarHostEndUserIDPUsername,
			fleet.FleetVarHostEndUserIDPUsernameLocalPart,
			fleet.FleetVarHostEndUserIDPGroups,
			fleet.FleetVarHostEndUserIDPDepartment,
			fleet.FleetVarHostEndUserIDPFullname,
			fleet.FleetVarHostEndUserIDPExternalID:
			// onError in the profile processor writes a per-host failure
			// record; here we just capture the per-variable detail string so
			// we can surface it through UnresolvableAppConfigVarError.
			var detail string
			replaced, ok, err := profiles.ReplaceHostEndUserIDPVariables(
				ctx, ds, name, contents, host.UUID, idpUUIDCache,
				func(d string) error { detail = d; return nil },
			)
			if err != nil {
				return nil, ctxerr.Wrap(ctx, err, "substitute host idp variable in app config")
			}
			if !ok {
				return nil, &UnresolvableAppConfigVarError{FleetVar: name, Detail: detail}
			}
			contents = replaced
		default:
			// The validator restricts to FleetVarsSupportedInAppleAppConfig at
			// write time, so an unknown variable here is either one Fleet 5
			// removed, saved before the upgrade, or a drift between the
			// validator and this switch. Treat it as unresolvable rather than
			// silently leaving the literal token in the device-bound XML.
			var detail string
			if err := fleet.FindRemovedFleetVariable(name); err != nil {
				detail = err.Error()
			}
			return nil, &UnresolvableAppConfigVarError{FleetVar: name, Detail: detail}
		}
	}

	if hasHostVitals {
		expanded, err := ds.ExpandCustomHostVitals(ctx, host.HostID, contents)
		if err != nil {
			// Callers fail the install on ErrUnresolvableAppConfigVar, which is the
			// right outcome for a host with no value, so fold the vital error into it.
			if missing, ok := errors.AsType[*fleet.MissingCustomHostVitalValueError](err); ok {
				return nil, &UnresolvableAppConfigVarError{Detail: missing.Error()}
			}
			return nil, ctxerr.Wrap(ctx, err, "expand custom host vitals in app config")
		}
		contents = expanded
	}

	return []byte(contents), nil
}

// InstallApplicationParams carries the per-host inputs needed to build an
// `InstallApplication` MDM command plist for either a VPP or in-house
// (`.ipa`) Apple app.
//
// Configuration is the managed-app-configuration <dict>...</dict> bytes for
// the host. It is included only for iOS / iPadOS — macOS VPP installs always
// drop it. Empty or nil omits the `<key>Configuration>` entry, which Apple
// treats as "clear any managed config for this app on next apply."
type InstallApplicationParams struct {
	// CommandUUID is the MDM command UUID (== upcoming_activities.execution_id).
	CommandUUID string

	// HostPlatform is the host's OS family ("ios" / "ipados" / "darwin").
	// Determines ManagementFlags and whether Configuration is included.
	HostPlatform string

	// ITunesStoreID is the App Store / VPP adam id. Mutually exclusive with
	// ManifestURL.
	ITunesStoreID string

	// ManifestURL is the in-house `.ipa` manifest URL. Mutually exclusive with
	// ITunesStoreID.
	ManifestURL string

	// Configuration is the stored managed-app-configuration <dict>...</dict>
	// bytes. Callers of BuildInstallApplicationCommand must do any
	// per-host substitution before passing it in.
	Configuration []byte

	// IsUserEnrollment indicates this command targets an Account-Driven User
	// Enrolled (BYOD) host. When true, ChangeManagementState is omitted because
	// Apple rejects it on the User Enrollment channel.
	IsUserEnrollment bool
}

// BuildInstallApplicationCommandForHost fills in the Fleet variables and custom host vitals in params.Configuration with the
// host's values and builds the command. The error matches ErrUnresolvableAppConfigVar when the host has no value for one of
// them or its values make the configuration invalid. Any other error, such as a database error, says nothing about the host.
func BuildInstallApplicationCommandForHost(
	ctx context.Context,
	ds fleet.Datastore,
	params InstallApplicationParams,
	host AppConfigSubstitutionHost,
) ([]byte, error) {
	substituted, err := SubstituteFleetVarsInAppConfig(ctx, ds, params.Configuration, host)
	if err != nil {
		return nil, err
	}
	params.Configuration = substituted
	params.HostPlatform = host.Platform
	cmd, err := BuildInstallApplicationCommand(params)
	if err != nil {
		return nil, &UnresolvableAppConfigVarError{Detail: fmt.Sprintf("The app's configuration isn't valid: %s", err)}
	}
	return cmd, nil
}

// BuildInstallApplicationCommand returns the XML plist for the given host's
// `InstallApplication` MDM command. Caller inserts the bytes directly into
// `nano_commands.command`.
//
// For iOS / iPadOS / tvOS hosts, the `Configuration` dict is injected when
// params supplies non-empty configuration bytes. If its only root key is
// `Command`, its `ManagementFlags`, `Configuration` and `Attributes` are
// injected instead. For macOS, configuration is
// always omitted regardless of the input — that's intentional and matches the
// service-layer silent-drop behavior.
func BuildInstallApplicationCommand(params InstallApplicationParams) ([]byte, error) {
	options, err := commandOptionsFromUserConfiguration(params.HostPlatform, params.Configuration)
	if err != nil {
		return nil, err
	}

	var b strings.Builder
	b.Grow(1024 + len(options.Configuration) + len(options.Attributes))

	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Command</key>
  <dict>
    <key>InstallAsManaged</key>
    <true/>
    <key>ManagementFlags</key>
    <integer>`)
	fmt.Fprintf(&b, "%d", options.ManagementFlags)
	b.WriteString(`</integer>
`)
	// Apple rejects ChangeManagementState on the Account-Driven User Enrollment
	// channel. Omit it for User Enrollment; include it everywhere else.
	if !params.IsUserEnrollment {
		b.WriteString(`    <key>ChangeManagementState</key>
    <string>Managed</string>
`)
	}
	b.WriteString(`    <key>Options</key>
    <dict>
      <key>PurchaseMethod</key>
      <integer>1</integer>
    </dict>
`)

	if len(options.Configuration) > 0 {
		b.WriteString("    <key>Configuration</key>\n    ")
		b.Write(options.Configuration)
		b.WriteString("\n")
	}

	if len(options.Attributes) > 0 {
		b.WriteString("    <key>Attributes</key>\n    ")
		b.Write(options.Attributes)
		b.WriteString("\n")
	}

	b.WriteString(`    <key>RequestType</key>
    <string>InstallApplication</string>
`)
	switch {
	case params.ITunesStoreID != "":
		fmt.Fprintf(&b, "    <key>iTunesStoreID</key>\n    <integer>%s</integer>\n", params.ITunesStoreID)
	case params.ManifestURL != "":
		fmt.Fprintf(&b, "    <key>ManifestURL</key>\n    <string>%s</string>\n", params.ManifestURL)
	}

	b.WriteString(`  </dict>
  <key>CommandUUID</key>
  <string>`)
	b.WriteString(params.CommandUUID)
	b.WriteString(`</string>
</dict>
</plist>`)

	return []byte(b.String()), nil
}

// commandOptions holds the InstallApplication command keys that a user configuration can set.
// Configuration and Attributes are bare <dict>...</dict> bytes.
type commandOptions struct {
	ManagementFlags uint64
	Configuration   []byte
	Attributes      []byte
}

func commandOptionsFromUserConfiguration(hostPlatform string, userConfiguration []byte) (commandOptions, error) {
	var managementFlags uint64
	if fleet.IsAppleMDMOnlyPlatform(hostPlatform) {
		// MDM-only Apple platforms: remove the app when MDM is removed.
		managementFlags = 1
	}
	// macOS keeps the app on MDM removal (flag 0).

	options := commandOptions{ManagementFlags: managementFlags}

	// Configuration is iOS/iPadOS/tvOS-only.
	if !fleet.IsAppleMDMOnlyPlatform(hostPlatform) || len(userConfiguration) == 0 {
		return options, nil
	}

	var root map[string]any
	err := plist.NewXMLDecoder(bytes.NewReader(userConfiguration)).Decode(&root)
	if err != nil {
		return commandOptions{}, fmt.Errorf("parse user configuration: %w", err)
	}

	// If `Command` isn't the only root key, send the whole stored configuration as the `Configuration` key.
	commandValue, hasCommandKey := root["Command"]
	if !hasCommandKey || len(root) != 1 {
		// Marshal the parsed dict so XML the parser skipped doesn't reach the device.
		options.Configuration, err = marshalPlistDict(root)
		if err != nil {
			return commandOptions{}, fmt.Errorf("marshal Configuration: %w", err)
		}
		return options, nil
	}

	command, ok := commandValue.(map[string]any)
	if !ok {
		return commandOptions{}, errors.New(`"Command" must be a dict`)
	}

	managementFlagsValue, hasManagementFlags := command["ManagementFlags"]
	if hasManagementFlags {
		managementFlagsFromCommand, ok := managementFlagsValue.(uint64)
		if !ok {
			return commandOptions{}, errors.New(`"ManagementFlags" must be an integer`)
		}
		options.ManagementFlags = managementFlagsFromCommand
	}

	configurationValue, hasConfiguration := command["Configuration"]
	if hasConfiguration {
		configuration, ok := configurationValue.(map[string]any)
		if !ok {
			return commandOptions{}, errors.New(`"Configuration" must be a dict`)
		}
		options.Configuration, err = marshalPlistDict(configuration)
		if err != nil {
			return commandOptions{}, fmt.Errorf("marshal Configuration: %w", err)
		}
	}

	attributesValue, hasAttributes := command["Attributes"]
	if hasAttributes {
		attributes, ok := attributesValue.(map[string]any)
		if !ok {
			return commandOptions{}, errors.New(`"Attributes" must be a dict`)
		}
		options.Attributes, err = marshalPlistDict(attributes)
		if err != nil {
			return commandOptions{}, fmt.Errorf("marshal Attributes: %w", err)
		}
	}

	return options, nil
}

func marshalPlistDict(dict map[string]any) ([]byte, error) {
	marshaled, err := plist.MarshalIndent(dict, "  ")
	if err != nil {
		return nil, err
	}
	return stripPlistWrapper(marshaled), nil
}

// stripPlistWrapper removes <?xml ...?>, <!DOCTYPE ...>, and <plist>...</plist>
// wrapping, returning just the bare <dict>...</dict>. No-op on bare fragments.
func stripPlistWrapper(b []byte) []byte {
	s := strings.TrimSpace(string(b))
	if strings.HasPrefix(s, "<?xml") {
		if idx := strings.Index(s, "?>"); idx >= 0 {
			s = strings.TrimSpace(s[idx+2:])
		}
	}
	if strings.HasPrefix(s, "<!DOCTYPE") {
		if idx := strings.Index(s, ">"); idx >= 0 {
			s = strings.TrimSpace(s[idx+1:])
		}
	}
	if strings.HasPrefix(s, "<plist") {
		if idx := strings.Index(s, ">"); idx >= 0 {
			s = strings.TrimSpace(s[idx+1:])
		}
		if strings.HasSuffix(s, "</plist>") {
			s = strings.TrimSpace(s[:len(s)-len("</plist>")])
		}
	}
	return []byte(s)
}
