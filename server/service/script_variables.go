package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/fleetdm/fleet/v4/ee/server/service/scep"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/profiles"
	"github.com/fleetdm/fleet/v4/server/variables"
)

const (
	powerShellParamBlockMsg = "Fleet couldn't run this script because Fleet variables and custom host vitals aren't supported inside a PowerShell param() block. Use the variable in the script body instead."
	unsupportedInterpMsg    = "Fleet couldn't run this script because its interpreter isn't supported."
	noPlatformMsg           = "There is no platform for this host. Fleet couldn't populate Fleet variables."
)

// expandScriptHostValues resolves supported $FLEET_VAR_* and
// $FLEET_HOST_VITAL_* references in contents for the given host. Values are
// defined in a preamble, or escaped and substituted for Python, so a value is
// never parsed as script source. It returns the expanded contents, or a
// non-empty failureMessage when a variable can't be resolved for this host
// (one line per failing variable).
//
// Callers expand secrets first: these values are end-user-influenced (IdP
// data, per-host values), so any $FLEET_SECRET_* text they carry must stay
// literal.
//
// Unsupported variable names are left untouched, since validation rejects them
// in new content and content saved before validation shipped must keep working.
// On the Python path that holds except for an unsupported name that extends a
// supported one (e.g. $FLEET_VAR_HOST_UUID_LEGACY), whose prefix
// variables.Replace rewrites along with the supported variable.
func (svc *Service) expandScriptHostValues(ctx context.Context, host *fleet.Host, contents string) (expanded string, failureMessage string, err error) {
	fleetVars := variables.Find(contents)
	vitalIDs := fleet.FindCustomHostVitalIDs(contents)
	if len(fleetVars) == 0 && len(vitalIDs) == 0 {
		return contents, "", nil
	}

	// defensive re-check in case variable-bearing content slipped past upload
	// validation (e.g. saved before validation shipped, or the license expired)
	if len(fleetVars) > 0 && !license.IsPremium(ctx) {
		return "", "Fleet couldn't run this script because it uses variables, which require a Fleet Premium license.", nil
	}

	supported := make([]string, 0, len(fleetVars))
	for _, v := range fleetVars {
		if slices.Contains(fleet.FleetVarsSupportedInScripts, fleet.FleetVarName(v)) {
			supported = append(supported, v)
		}
	}
	if len(supported) == 0 && len(vitalIDs) == 0 {
		return contents, "", nil
	}

	dialect, dialectFailure := scriptFleetVarDialect(host, contents)
	if dialectFailure != "" {
		return "", dialectFailure, nil
	}

	// collect all failures instead of stopping at the first one so the admin
	// can fix everything in one pass
	var failures []string
	fail := func(errMsg string) error {
		failures = append(failures, errMsg)
		return nil
	}

	// keyed by full variable name so Fleet variables and custom host vitals share one map
	resolved := make(map[string]string, len(supported)+len(vitalIDs))
	hostIDForUUIDCache := map[string]uint{host.UUID: host.ID}
	var ndesCA *fleet.NDESSCEPProxyCA
	for _, v := range supported {
		var value string
		switch fleet.FleetVarName(v) {
		case fleet.FleetVarNDESSCEPChallenge:
			// fetched after the loop, once nothing else can stop the script
			// from running
			groupedCAs, err := svc.ds.GetGroupedCertificateAuthorities(ctx, true)
			if err != nil {
				return "", "", ctxerr.Wrap(ctx, err, "get certificate authorities for script")
			}
			if groupedCAs.NDESSCEP == nil {
				_ = fail(fleet.NDESNotConfiguredMsg)
				continue
			}
			ndesCA = groupedCAs.NDESSCEP
			continue
		case fleet.FleetVarHostUUID:
			value = host.UUID
			if value == "" {
				_ = fail(fmt.Sprintf("There is no UUID for this host. Fleet couldn't populate $FLEET_VAR_%s.", v))
				continue
			}
		case fleet.FleetVarHostHardwareSerial:
			value = host.HardwareSerial
			if value == "" {
				_ = fail(fmt.Sprintf("There is no hardware serial for this host. Fleet couldn't populate $FLEET_VAR_%s.", v))
				continue
			}
		case fleet.FleetVarHostPlatform:
			value = host.Platform
			if value == "darwin" {
				value = "macos"
			}
		default: // the IdP variables
			idpValue, _, ok, err := profiles.ResolveHostEndUserIDPValue(ctx, svc.ds, v, host.UUID, hostIDForUUIDCache, fail)
			if err != nil {
				return "", "", ctxerr.Wrap(ctx, err, "resolve IdP variable for script")
			}
			if !ok {
				// the fail callback recorded the reason
				continue
			}
			value = idpValue
		}

		name := fleet.ServerVarPrefix + v
		// a NUL silently truncates the line for the interpreter
		if strings.ContainsRune(value, 0) {
			_ = fail(nulValueMsg(name))
			continue
		}
		resolved[name] = value
	}

	if len(vitalIDs) > 0 {
		vitalFailures, err := svc.resolveScriptCustomHostVitals(ctx, host.ID, contents, vitalIDs, resolved)
		if err != nil {
			return "", "", err
		}
		failures = append(failures, vitalFailures...)
	}

	if ndesCA != nil && len(failures) == 0 {
		// the preamble insertion below would fail anyway; check first so the
		// failure doesn't cost a challenge
		if err := variables.CheckPreamble(contents, dialect); err != nil {
			if errors.Is(err, variables.ErrPowerShellLeadingParamBlock) {
				return "", powerShellParamBlockMsg, nil
			}
			return "", "", ctxerr.Wrap(ctx, err, "check fleet variable preamble")
		}
		challenge, failure, err := svc.scriptNDESChallenge(ctx, *ndesCA)
		if err != nil {
			return "", "", err
		}
		if failure != "" {
			return "", failure, nil
		}
		resolved[fleet.ServerVarPrefix+string(fleet.FleetVarNDESSCEPChallenge)] = challenge
	}

	if len(failures) > 0 {
		return "", strings.Join(failures, "\n"), nil
	}
	if len(resolved) == 0 {
		return contents, "", nil
	}

	if dialect == variables.DialectPython {
		contents = fleet.MaybeExpand(contents, func(name string, _, _ int) (string, bool) {
			if !strings.HasPrefix(name, fleet.CustomHostVitalPrefix) {
				return "", false
			}
			value, ok := resolved[name]
			if !ok {
				return "", false
			}
			return variables.PythonEscape(value), true
		})
		// supported is longest-first from variables.Find, which keeps a shorter
		// name from matching inside a longer token that contains it
		for _, name := range supported {
			value, ok := resolved[fleet.ServerVarPrefix+name]
			if !ok {
				continue
			}
			contents = variables.Replace(contents, name, variables.PythonEscape(value))
		}
		return contents, "", nil
	}

	expanded, err = variables.InsertPreamble(contents, variables.Preamble(resolved, dialect), dialect)
	switch {
	case errors.Is(err, variables.ErrPowerShellLeadingParamBlock):
		return "", powerShellParamBlockMsg, nil
	case err != nil:
		return "", "", ctxerr.Wrap(ctx, err, "insert fleet variable preamble")
	}
	return expanded, "", nil
}

// scriptNDESChallenge fetches a challenge from the NDES admin URL. The
// challenge must never be logged.
func (svc *Service) scriptNDESChallenge(ctx context.Context, ca fleet.NDESSCEPProxyCA) (challenge string, failureMessage string, err error) {
	challenge, err = svc.scepConfigService.GetNDESSCEPChallenge(ctx, ca)
	// a dropped request is not the CA's failure and must not fail the run
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", "", ctxerr.Wrap(ctx, ctxErr, "get NDES challenge for script")
	}
	switch {
	case err != nil:
		return "", scep.NDESChallengeErrorToScriptDetail(err), nil
	case strings.ContainsRune(challenge, 0):
		return "", nulValueMsg(fleet.ServerVarPrefix + string(fleet.FleetVarNDESSCEPChallenge)), nil
	}
	return challenge, "", nil
}

// resolveScriptCustomHostVitals adds the host's value for each referenced
// custom host vital to resolved, and returns a failure line for the vitals it
// couldn't resolve.
func (svc *Service) resolveScriptCustomHostVitals(ctx context.Context, hostID uint, contents string, vitalIDs []uint, resolved map[string]string) ([]string, error) {
	hostVitals, err := svc.ds.GetHostCustomHostVitals(ctx, hostID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get custom host vitals for script")
	}
	byID := make(map[uint]fleet.HostCustomHostVital, len(hostVitals))
	for _, v := range hostVitals {
		byID[v.CustomHostVitalID] = v
	}

	// a reference may zero-pad its ID ($FLEET_HOST_VITAL_01), and the script
	// reads the variable by that spelling, so each spelling gets the value
	spellings := make(map[uint][]string, len(vitalIDs))
	for _, suffix := range fleet.ContainsPrefixVars(contents, fleet.CustomHostVitalPrefix) {
		id, err := strconv.ParseUint(suffix, 10, strconv.IntSize)
		if err != nil || id == 0 || slices.Contains(spellings[uint(id)], suffix) {
			continue
		}
		spellings[uint(id)] = append(spellings[uint(id)], suffix)
	}

	var failures []string
	missing := &fleet.MissingCustomHostVitalValueError{}
	for _, id := range vitalIDs {
		vital := byID[id]
		// an empty value counts as unset, same as for profiles
		if vital.Value == "" {
			missing.MissingIDs = append(missing.MissingIDs, id)
			missing.MissingNames = append(missing.MissingNames, vital.Name)
			continue
		}
		name := fmt.Sprintf("%s%d", fleet.CustomHostVitalPrefix, id)
		if strings.ContainsRune(vital.Value, 0) {
			failures = append(failures, nulValueMsg(name))
			continue
		}
		for _, suffix := range spellings[id] {
			resolved[fleet.CustomHostVitalPrefix+suffix] = vital.Value
		}
	}
	if len(missing.MissingIDs) > 0 {
		failures = append(failures, missing.Error())
	}
	return failures, nil
}

func nulValueMsg(name string) string {
	return fmt.Sprintf("The value for $%s contains an invalid character. Fleet couldn't populate it.", name)
}

// scriptFleetVarDialect returns the interpreter to write the preamble for, or a
// message explaining why variables can't be delivered to it. Platform decides
// first: on Windows fleetd runs the script through PowerShell whatever shebang
// it carries.
func scriptFleetVarDialect(host *fleet.Host, contents string) (variables.Dialect, string) {
	if host.Platform == "" {
		return 0, noPlatformMsg
	}
	if fleet.IsWindowsPlatform(host.Platform) {
		return variables.DialectPowerShell, ""
	}
	kind, _, err := fleet.ShebangInfo(contents)
	switch {
	case err != nil:
		return 0, unsupportedInterpMsg
	case kind == fleet.ShebangPython:
		return variables.DialectPython, ""
	}
	return variables.DialectPOSIX, ""
}

// isNotificationScript identifies an end user notification by the script Fleet
// queued for it. Its stored contents always hold the notification URL variable,
// since Fleet only ever expands that into the copy fleetd fetches, so this holds
// whatever the notification's execution_id points at by now. Both the fetch and
// the result path ask this, and they have to agree.
func isNotificationScript(script *fleet.HostScriptResult) bool {
	// admin-written scripts are never internal, so this skips them without a scan
	if !script.IsInternal {
		return false
	}
	return slices.Contains(variables.Find(script.ScriptContents), string(fleet.FleetVarPatchNotificationURL))
}

// expandNotificationURL resolves $FLEET_VAR_PATCH_NOTIFICATION_URL to the
// notification's device page URL. It resolves here rather than when the script
// is queued so script_contents never holds a live credential.
func (svc *Service) expandNotificationURL(ctx context.Context, host *fleet.Host, script *fleet.HostScriptResult, notificationUUID string) (expanded string, failureMessage string) {
	// orbit generates this token and sends it on check-in, so Fleet waits for one
	// rather than minting it here
	token, err := svc.ds.GetDeviceAuthTokenIfFresh(ctx, host.ID, hostDeviceAuthTokenTTL)
	switch {
	case err == nil:
		// OK
	case fleet.IsNotFound(err):
		svc.logger.InfoContext(ctx, "host has no fresh device auth token to notify against, waiting for it to send one",
			"host_id", host.ID)
		return "", "Fleet is waiting for this host to send a current authentication token."
	default:
		svc.logger.ErrorContext(ctx, "failed to check a host's device auth token", "host_id", host.ID, "err", err)
		return "", "Fleet couldn't check this host's authentication token."
	}

	appConfig, err := svc.ds.AppConfig(ctx)
	if err != nil {
		svc.logger.ErrorContext(ctx, "failed to load app config to build a notification url", "err", err)
		return "", "Fleet couldn't load its configuration to build the notification URL."
	}

	notificationURL := fmt.Sprintf("%s/device/%s/notifications/%s",
		strings.TrimRight(appConfig.ServerSettings.ServerURL, "/"), token, notificationUUID)

	return variables.Replace(script.ScriptContents, string(fleet.FleetVarPatchNotificationURL), notificationURL), ""
}
