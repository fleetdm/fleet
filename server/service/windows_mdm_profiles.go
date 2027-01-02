package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/fleetdm/fleet/v4/pkg/mdm/profilevalidation"
	"github.com/fleetdm/fleet/v4/server/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm"
	microsoft_mdm "github.com/fleetdm/fleet/v4/server/mdm/microsoft"
	"github.com/fleetdm/fleet/v4/server/mdm/microsoft/syncml"
	"github.com/fleetdm/fleet/v4/server/platform/endpointer"
	"github.com/fleetdm/fleet/v4/server/variables"
)

func (svc *Service) NewMDMWindowsConfigProfile(ctx context.Context, teamID uint, profileName string, data []byte, labelsInclude []string, labelsMembershipMode fleet.MDMLabelsMode, labelsExcludeAny []string, description string, selfService, hidden bool) (*fleet.MDMWindowsConfigProfile, error) {
	if err := svc.authz.Authorize(ctx, &fleet.MDMConfigProfileAuthz{TeamID: &teamID}, fleet.ActionWrite); err != nil {
		return nil, ctxerr.Wrap(ctx, err)
	}

	if err := fleet.ValidateMDMProfileDescription(description); err != nil {
		return nil, ctxerr.Wrap(ctx, err)
	}
	if err := validateProfileDeployFlags(ctx, selfService, hidden, false, "Couldn't add. "); err != nil {
		return nil, ctxerr.Wrap(ctx, err)
	}
	validation, err := svc.lenientProfileValidationMode(ctx)
	if err != nil {
		return nil, err
	}
	cp, usesFleetVars, teamName, err := svc.parseAndValidateWindowsConfigProfile(ctx, teamID, profileName, data, labelsInclude, labelsMembershipMode, labelsExcludeAny, "Couldn't add. ", validation, true)
	if err != nil {
		return nil, profileValidationUserError(err, false)
	}
	cp.Description = description
	cp.Hidden = hidden

	newCP, err := svc.ds.NewMDMWindowsConfigProfile(ctx, *cp, usesFleetVars)
	if err != nil {
		if _, ok := errors.AsType[endpointer.ExistsErrorInterface](err); ok {
			err = fleet.NewInvalidArgumentError("profile", SameProfileNameUploadErrorMsg).
				WithStatus(http.StatusConflict)
		}
		return nil, ctxerr.Wrap(ctx, err)
	}

	var (
		actTeamID   *uint
		actTeamName *string
	)
	if teamID > 0 {
		actTeamID = &teamID
		actTeamName = &teamName
	}
	if err := svc.NewActivity(
		ctx, authz.UserFromContext(ctx), &fleet.ActivityTypeCreatedWindowsProfile{
			TeamID:      actTeamID,
			TeamName:    actTeamName,
			ProfileName: newCP.Name,
		},
	); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "logging activity for create mdm windows config profile")
	}

	return newCP, nil
}

// parseAndValidateWindowsConfigProfile runs the validation shared by the
// create and update paths. It returns the constructed profile (with labels
// set), the Fleet variable names it uses, and the team's name (empty string
// for no team).
// contentChanged is false when an edit resends the stored file, which skips the disk encryption conflict check.
func (svc *Service) parseAndValidateWindowsConfigProfile(ctx context.Context, teamID uint, profileName string, data []byte, labelsInclude []string, labelsMembershipMode fleet.MDMLabelsMode, labelsExcludeAny []string, errPrefix string, validation *profilevalidation.Mode, contentChanged bool) (*fleet.MDMWindowsConfigProfile, []fleet.FleetVarName, string, error) {
	// check that Windows MDM is enabled - the middleware of that endpoint checks
	// only that any MDM is enabled, maybe it's just macOS
	if err := svc.VerifyMDMWindowsConfigured(ctx); err != nil {
		err := fleet.NewInvalidArgumentError("profile", fleet.WindowsMDMNotConfiguredMessage).WithStatus(http.StatusBadRequest)
		return nil, nil, "", ctxerr.Wrap(ctx, err, "check windows MDM enabled")
	}

	lic, err := svc.License(ctx)
	if err != nil {
		return nil, nil, "", ctxerr.Wrap(ctx, err, "checking license")
	}

	var teamName string
	if teamID > 0 {
		if lic == nil || !lic.IsPremium() {
			return nil, nil, "", ctxerr.Wrap(ctx, fleet.ErrMissingLicense)
		}
		tm, err := svc.EnterpriseOverrides.TeamByIDOrName(ctx, &teamID, nil)
		if err != nil {
			return nil, nil, "", ctxerr.Wrap(ctx, err)
		}
		teamName = tm.Name
	}

	if len(labelsInclude) > 0 || len(labelsExcludeAny) > 0 {
		if lic == nil || !lic.IsPremium() {
			return nil, nil, "", ctxerr.Wrap(ctx, fleet.NewLicenseErrorWithCause(fleet.ConfigProfileLabelScopingPremiumCauseMsg), "checking license for profile label scoping")
		}
	}

	cp := fleet.MDMWindowsConfigProfile{
		TeamID: &teamID,
		Name:   profileName,
		SyncML: data,
	}
	if err := cp.ValidateUserProvided(license.IsPremium(ctx)); err != nil {
		if errors.Is(err, fleet.ErrMissingLicense) {
			return nil, nil, "", ctxerr.Wrap(ctx, err)
		}
		msg := err.Error()

		// this is not great, but since the validations are shared between the CLI
		// and the API, we must make some changes to error message here.
		if ix := strings.Index(msg, "To control these settings,"); ix >= 0 {
			msg = strings.TrimSpace(msg[:ix])
		}
		err := &fleet.BadRequestError{Message: errPrefix + msg}
		return nil, nil, "", ctxerr.Wrap(ctx, err, "validate profile")
	}
	// After ValidateUserProvided, which keeps its own 400s for reserved and
	// empty names; this adds the limits shared with the other profile types.
	if err := fleet.ValidateMDMProfileName(cp.Name); err != nil {
		return nil, nil, "", ctxerr.Wrap(ctx, err)
	}

	if overlap := fleet.LabelOverlap(labelsInclude, labelsExcludeAny); overlap != "" {
		return nil, nil, "", ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("labels", fmt.Sprintf("label %q cannot appear in both include and exclude lists", overlap)))
	}
	includeLabels, excludeLabels, err := svc.validateProfileLabelSets(ctx, &teamID, labelsInclude, labelsExcludeAny)
	if err != nil {
		return nil, nil, "", ctxerr.Wrap(ctx, err, "validating labels")
	}
	switch labelsMembershipMode {
	case fleet.LabelsIncludeAny:
		cp.LabelsIncludeAny = includeLabels
	default:
		// default include all
		cp.LabelsIncludeAll = includeLabels
	}
	cp.LabelsExcludeAny = excludeLabels

	if err := fleet.ValidateEmbeddedSecretsAndCustomHostVitals(ctx, svc.ds, []string{string(cp.SyncML)}); err != nil {
		return nil, nil, "", ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("profile", err.Error()))
	}

	groupedCAs, err := svc.ds.GetGroupedCertificateAuthorities(ctx, true)
	if err != nil {
		return nil, nil, "", ctxerr.Wrap(ctx, err, "getting grouped certificate authorities")
	}

	// Validated expanded, like the batch path, so a secret's value is checked (a SCEP challenge's characters, a
	// schema's types); the expanded copy stays local and cp.SyncML is stored unexpanded.
	expanded := string(cp.SyncML)
	if len(fleet.ContainsPrefixVars(expanded, fleet.ServerSecretPrefix)) > 0 {
		expanded, err = svc.ds.ExpandEmbeddedSecrets(ctx, expanded)
		if err != nil {
			return nil, nil, "", ctxerr.Wrap(ctx, fleet.NewInvalidArgumentError("profile", err.Error()))
		}
		// ValidateUserProvided classified the stored form; a secret can supply the BitLocker target.
		cp.TargetsBitLockerCSP = fleet.SyncMLTargetsBitLockerCSP([]byte(expanded))

		// ValidateUserProvided also ran the BitLocker license check on the stored form, so check the expanded
		// copy too, as the batch path does. Scan every <LocURI> instead of re-running ValidateUserProvided,
		// which stops at the first validation error and would miss a BitLocker LocURI that comes after one.
		if !license.IsPremium(ctx) && expandedSyncMLHasBitLockerLocURI([]byte(expanded)) {
			return nil, nil, "", ctxerr.Wrap(ctx, fleet.ErrMissingLicense)
		}
	}

	foundVars, err := validateWindowsProfileFleetVariables(expanded, lic, groupedCAs)
	if err != nil {
		return nil, nil, "", ctxerr.Wrap(ctx, err)
	}

	// Collect Fleet variables used in the profile
	var usesFleetVars []fleet.FleetVarName
	for _, varName := range foundVars {
		usesFleetVars = append(usesFleetVars, fleet.FleetVarName(varName))
	}

	if validation != nil {
		if err := svc.validateProfileSchema(ctx, profileSchemaWindowsProfile, []byte(expanded), validation, cp.Name, teamID); err != nil {
			return nil, nil, "", err
		}
	}

	if err := svc.handleWindowsProfileSoftwareUpdate(ctx, cp.SyncML, teamID); err != nil {
		return nil, nil, "", ctxerr.Wrap(ctx, err, "handling windows profile software update")
	}

	if contentChanged {
		if err := svc.checkWindowsProfileDiskEncryption(ctx, &cp, []byte(expanded), teamID); err != nil {
			return nil, nil, "", err
		}
	}

	return &cp, usesFleetVars, teamName, nil
}

// expandedSyncMLHasBitLockerLocURI reports whether any <LocURI> in a secret-expanded Windows profile targets the
// BitLocker CSP. It checks every <LocURI>, like ValidateUserProvided does for the license, rather than only
// Item/Target LocURIs, and it doesn't stop at LocURI format errors. LocURIs read before malformed XML still count.
func expandedSyncMLHasBitLockerLocURI(syncML []byte) bool {
	dec := xml.NewDecoder(bytes.NewReader(syncML))
	dec.Strict = true
	var inLocURI bool
	var locURI strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "LocURI" {
				inLocURI = true
				locURI.Reset()
			}
		case xml.CharData:
			if inLocURI {
				locURI.Write(t)
			}
		case xml.EndElement:
			if t.Name.Local == "LocURI" && inLocURI {
				inLocURI = false
				if fleet.LocURITargetsReservedNode(locURI.String(), syncml.FleetBitLockerTargetLocURI) {
					return true
				}
			}
		}
	}
}

// updateMDMWindowsConfigProfile implements the Windows branch of
// UpdateMDMConfigProfile. A Windows .xml carries no identifier, so the profile is
// keyed by UUID here. An empty profileName keeps the stored name; a nil
// description keeps the stored description. The rename is in place, unlike
// GitOps, which matches on name and so treats a rename as delete-then-insert.
func (svc *Service) updateMDMWindowsConfigProfile(ctx context.Context, profileUUID string, profileName string, profile []byte, labelsInclude []string, labelsMembershipMode fleet.MDMLabelsMode, labelsExcludeAny []string, description *string, selfService, hidden *bool) error {
	// first we perform a basic authz check
	if err := svc.authz.Authorize(ctx, &fleet.Team{}, fleet.ActionRead); err != nil {
		return ctxerr.Wrap(ctx, err)
	}

	if err := svc.VerifyMDMWindowsConfigured(ctx); err != nil {
		return err
	}

	existing, err := svc.ds.GetMDMWindowsConfigProfile(ctx, profileUUID)
	if err != nil {
		return ctxerr.Wrap(ctx, err)
	}

	teamID, teamName, err := svc.resolveProfileTeam(ctx, existing.TeamID)
	if err != nil {
		return err
	}

	// now we can do a specific authz check based on team id of profile before we update it
	if err := svc.authz.Authorize(ctx, &fleet.MDMConfigProfileAuthz{TeamID: existing.TeamID}, fleet.ActionWrite); err != nil {
		return ctxerr.Wrap(ctx, err)
	}

	// prevent editing profiles that are managed by Fleet
	fleetNames := mdm.FleetReservedProfileNames()
	if _, ok := fleetNames[existing.Name]; ok {
		return &fleet.BadRequestError{
			Message:     "profiles managed by Fleet can't be edited using this endpoint.",
			InternalErr: fmt.Errorf("editing profile %s for fleet %s not allowed because it's managed by Fleet", existing.Name, teamName),
		}
	}

	name := existing.Name
	if profileName != "" {
		name = profileName
	}
	newDescription := existing.Description
	if description != nil {
		if err := fleet.ValidateMDMProfileDescription(*description); err != nil {
			return ctxerr.Wrap(ctx, err)
		}
		newDescription = *description
	}
	_, newHidden, err := resolveProfileDeployFlags(ctx, false, existing.Hidden, selfService, hidden, false, "Couldn't edit. ")
	if err != nil {
		return err
	}

	var cp *fleet.MDMWindowsConfigProfile
	var usesFleetVars []fleet.FleetVarName
	if len(profile) > 0 {
		var validation *profilevalidation.Mode
		changed := !bytes.Equal(profile, existing.SyncML)
		if changed {
			if validation, err = svc.lenientProfileValidationMode(ctx); err != nil {
				return err
			}
		}
		cp, usesFleetVars, _, err = svc.parseAndValidateWindowsConfigProfile(ctx, teamID, name, profile, labelsInclude, labelsMembershipMode, labelsExcludeAny, "Couldn't edit. ", validation, changed)
		if err != nil {
			return profileValidationUserError(err, true)
		}
	} else {
		// no new content -- only labels are being changed.
		if err := svc.checkLabelsOnlyProfileUpdate(ctx, labelsInclude, labelsExcludeAny); err != nil {
			return err
		}
		includeLabels, excludeLabels, err := svc.validateProfileLabelSets(ctx, &teamID, labelsInclude, labelsExcludeAny)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "validating labels")
		}
		if name != existing.Name {
			if err := fleet.ValidateMDMProfileName(name); err != nil {
				return ctxerr.Wrap(ctx, err)
			}
		}
		cp = &fleet.MDMWindowsConfigProfile{
			Name:   name,
			TeamID: existing.TeamID,
		}
		switch labelsMembershipMode {
		case fleet.LabelsIncludeAll:
			cp.LabelsIncludeAll = includeLabels
		case fleet.LabelsIncludeAny:
			cp.LabelsIncludeAny = includeLabels
		}
		cp.LabelsExcludeAny = excludeLabels
	}
	cp.ProfileUUID = profileUUID
	cp.Description = newDescription
	cp.Hidden = newHidden

	if _, err := svc.ds.UpdateMDMWindowsConfigProfile(ctx, *cp, usesFleetVars); err != nil {
		if _, ok := errors.AsType[endpointer.ExistsErrorInterface](err); ok {
			err = fleet.NewInvalidArgumentError("profile", SameProfileNameEditErrorMsg).WithStatus(http.StatusConflict)
		}
		return ctxerr.Wrap(ctx, err)
	}

	var (
		actTeamID   *uint
		actTeamName *string
	)
	if teamID > 0 {
		actTeamID = &teamID
		actTeamName = &teamName
	}
	if err := svc.NewActivity(
		ctx, authz.UserFromContext(ctx), &fleet.ActivityTypeEditedWindowsProfile{
			TeamID:      actTeamID,
			TeamName:    actTeamName,
			ProfileName: cp.Name,
		},
	); err != nil {
		return ctxerr.Wrap(ctx, err, "logging activity for edit mdm windows config profile")
	}

	return nil
}

// handleWindowsProfileSoftwareUpdate validates the preconditions for an OS-update
// (software update) profile: premium license and OS updates not already configured
// via settings. The "already exists" check and tracking-table insert happen
// atomically in ds.NewMDMWindowsConfigProfile.
func (svc *Service) handleWindowsProfileSoftwareUpdate(
	ctx context.Context,
	syncML []byte,
	teamID uint,
) error {
	if !fleet.ProfileTargetsReservedLocURI(syncML, syncml.FleetOSUpdateTargetLocURI) {
		return nil
	}

	lic, _ := license.FromContext(ctx)
	if lic == nil || !lic.IsPremium() {
		return fleet.ErrMissingLicense
	}

	osUpdatesConfigured, err := isWindowsOSUpdatesConfigured(ctx, teamID, svc)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "checking if Windows OS updates are configured")
	}
	if osUpdatesConfigured {
		return &fleet.BadRequestError{
			Message: fleet.OSUpdatesAlreadyConfiguredErrorMessage,
		}
	}

	return nil
}

// checkWindowsProfileDiskEncryption rejects a profile whose secret-expanded content conflicts with its fleet's saved
// Windows disk encryption settings. Free is left to the license check in ValidateUserProvided.
func (svc *Service) checkWindowsProfileDiskEncryption(ctx context.Context, cp *fleet.MDMWindowsConfigProfile, expanded []byte, teamID uint) error {
	if !cp.TargetsBitLockerCSP || !license.IsPremium(ctx) {
		return nil
	}
	cfg, err := svc.ds.GetConfigEnableDiskEncryption(ctx, &teamID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "getting disk encryption settings")
	}
	if fleet.SyncMLConflictsWithDiskEncryption(expanded, cfg) {
		return ctxerr.Wrap(ctx, &fleet.BadRequestError{Message: fleet.DiskEncryptionAlreadyEnforcedErrorMessage})
	}
	return nil
}

func isWindowsOSUpdatesConfigured(ctx context.Context, teamID uint, svc *Service) (bool, error) {
	var windowsOSUpdates fleet.WindowsUpdates
	if teamID > 0 {
		teamConfig, err := svc.ds.TeamMDMConfig(ctx, teamID)
		if err != nil {
			return false, ctxerr.Wrap(ctx, err, "getting team config")
		}
		windowsOSUpdates = teamConfig.WindowsUpdates
	} else {
		appConfig, err := svc.ds.AppConfig(ctx)
		if err != nil {
			return false, ctxerr.Wrap(ctx, err, "getting app config")
		}
		windowsOSUpdates = appConfig.MDM.WindowsUpdates
	}

	if windowsOSUpdates.Configured() {
		return true, nil
	}
	return false, nil
}

// fleetVarsSupportedInWindowsProfiles lists the Fleet variables that are
// supported in Windows configuration profiles.
// except prefix variables
var fleetVarsSupportedInWindowsProfiles = []fleet.FleetVarName{
	fleet.FleetVarHostUUID,
	fleet.FleetVarHostHardwareSerial,
	fleet.FleetVarSCEPWindowsCertificateID,
	fleet.FleetVarSCEPRenewalID,
	fleet.FleetVarCertificateRenewalID,
	fleet.FleetVarHostEndUserIDPUsername,
	fleet.FleetVarHostEndUserIDPUsernameLocalPart,
	fleet.FleetVarHostEndUserIDPFullname,
	fleet.FleetVarHostEndUserIDPDepartment,
	fleet.FleetVarHostEndUserIDPGroups,
	fleet.FleetVarHostEndUserIDPExternalID,
	fleet.FleetVarHostPlatform,
	fleet.FleetVarNDESSCEPChallenge,
	fleet.FleetVarNDESSCEPProxyURL,
	fleet.FleetVarConditionalAccessSCEPURL,
	fleet.FleetVarConditionalAccessSCEPChallenge,
}

var (
	subjectNameMissingRenewalIDMsg = "SubjectName item must contain the " + fleet.FleetVarCertificateRenewalID.WithPrefix() +
		" variable in the OU field. In some use cases, it can go in the CN field instead."
	subjectNameRenewalIDInOneOfManyCNsMsg = "SubjectName item can only have one CN field when the CN contains the " +
		fleet.FleetVarCertificateRenewalID.WithPrefix() + " variable."
	subjectNameEntityQuotedVariableMsg = `SubjectName values with Fleet variables can't use escaped quotes (&quot;). ` +
		`Remove them, or use a literal " instead.`
)

// validateSubjectNameRenewalID checks that a SubjectName <Data> has the renewal-ID variable in an OU or CN attribute, the
// two fields host certificate ingestion searches for the marker. OU is the norm, but some CAs (Okta) drop the OU from
// issued certificates. The legacy SCEP_RENEWAL_ID name is accepted for back-compat. The error carries the message for
// the admin.
func validateSubjectNameRenewalID(rawData string) error {
	if microsoft_mdm.HasEntityQuotedSubstitution(rawData) {
		return errors.New(subjectNameEntityQuotedVariableMsg)
	}
	var data strings.Builder
	// Only character data is read, from a profile the validators above already parsed; encoding/xml resolves no external entities.
	dec := xml.NewDecoder(strings.NewReader(rawData)) //nolint:gosec // G709: see above
	for {
		token, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return errors.New(subjectNameMissingRenewalIDMsg)
		}
		if text, ok := token.(xml.CharData); ok {
			data.Write(text)
		}
	}
	var commonNames int
	var inOU, inCN bool
	for _, attribute := range microsoft_mdm.SubjectNameAttributes(data.String()) {
		key, value, ok := strings.Cut(attribute, "=")
		if !ok {
			continue
		}
		switch strings.ToUpper(strings.TrimSpace(key)) {
		case "OU":
			inOU = inOU || fleet.FleetVarRenewalIDRegexp.MatchString(value)
		case "CN":
			commonNames++
			inCN = inCN || fleet.FleetVarRenewalIDRegexp.MatchString(value)
		}
	}
	switch {
	case inOU:
		return nil
	case !inCN:
		return errors.New(subjectNameMissingRenewalIDMsg)
	case commonNames > 1:
		// Ingestion keeps only one CN per certificate, so the one with the marker might not be it.
		return errors.New(subjectNameRenewalIDInOneOfManyCNsMsg)
	}
	return nil
}

func validateWindowsProfileFleetVariables(contents string, lic *fleet.LicenseInfo, groupedCAs *fleet.GroupedCertificateAuthorities) ([]string, error) {
	if err := fleet.ValidateNoHostSecretVariables(contents); err != nil {
		return nil, err
	}
	foundVars := variables.Find(contents)
	if len(foundVars) == 0 {
		return nil, nil
	}

	// Check for premium license if the profile contains Fleet variables
	if lic == nil || !lic.IsPremium() {
		return nil, fleet.ErrMissingLicense
	}

	// Check if all found variables are supported
	for _, varName := range foundVars {
		if !slices.Contains(fleetVarsSupportedInWindowsProfiles, fleet.FleetVarName(varName)) &&
			!strings.HasPrefix(varName, string(fleet.FleetVarCustomSCEPChallengePrefix)) &&
			!strings.HasPrefix(varName, string(fleet.FleetVarCustomSCEPProxyURLPrefix)) {
			return nil, fleet.NewInvalidArgumentError("profile", fmt.Sprintf("Fleet variable $FLEET_VAR_%s is not supported in Windows profiles.", varName))
		}
	}

	err := validateProfileCertificateAuthorityVariables(contents, lic, groupedCAs, caVarValidators{
		customSCEP:        additionalCustomSCEPValidationForWindowsProfiles,
		ndes:              additionalNDESValidationForWindowsProfiles,
		conditionalAccess: additionalConditionalAccessValidationForWindowsProfiles,
	})
	if err != nil {
		return nil, err
	}

	// Do additional validation that both custom SCEP URL and challenge vars are provided and not using different CA names etc.

	return foundVars, nil
}

// collectAllSyncMLItems returns all CmdItems from a SyncMLCmd, including items from nested
// commands within Atomic blocks (ReplaceCommands, AddCommands, ExecCommands).
func collectAllSyncMLItems(cmd *fleet.SyncMLCmd) []fleet.CmdItem {
	items := cmd.Items
	for _, nested := range cmd.ReplaceCommands {
		items = append(items, nested.Items...)
	}
	for _, nested := range cmd.AddCommands {
		items = append(items, nested.Items...)
	}
	for _, nested := range cmd.ExecCommands {
		items = append(items, nested.Items...)
	}
	return items
}

// containsFleetVar checks if s contains the given Fleet variable in either $FLEET_VAR_ or ${FLEET_VAR_} form.
func containsFleetVar(s string, v fleet.FleetVarName) bool {
	return strings.Contains(s, v.WithPrefix()) || strings.Contains(s, v.WithBraces())
}

// isFleetVar checks if s is exactly the given Fleet variable in either $FLEET_VAR_ or ${FLEET_VAR_} form.
func isFleetVar(s string, v fleet.FleetVarName) bool {
	return s == v.WithPrefix() || s == v.WithBraces()
}

func additionalNDESValidationForWindowsProfiles(contents string, ndesVars *NDESVarsFound) error {
	if ndesVars == nil {
		return nil
	}
	return validateWindowsSCEPURLAndChallengePlacement(contents, "NDES", fleet.FleetVarNDESSCEPProxyURL, fleet.FleetVarNDESSCEPChallenge)
}

// conditionalAccessChallengeInvalidMsg is the upload error when the challenge of a conditional access SCEP profile is
// missing, empty, or a literal with characters Windows can't encode as a PrintableString.
const conditionalAccessChallengeInvalidMsg = `The SCEP certificate's "Challenge" field must contain $FLEET_VAR_CONDITIONAL_ACCESS_SCEP_CHALLENGE, or a global enroll secret made of letters, numbers, spaces, and ' ( ) + , - . / : = ?`

// additionalConditionalAccessValidationForWindowsProfiles checks that the conditional access SCEP URL and challenge
// variables are in, and only in, the SCEP node's ServerURL and Challenge, and that the SubjectName carries the renewal
// ID. A literal challenge, which profiles written before the challenge variable carry (secret variables are expanded
// before validation), must be one Windows can send. The variable scan that gets us here reads raw XML, comments
// included, so the ServerURL item must be seen in the parsed items too.
func additionalConditionalAccessValidationForWindowsProfiles(contents string, conditionalAccessVars *ConditionalAccessVarsFound) error {
	if conditionalAccessVars == nil {
		return nil
	}
	urlVar := fleet.FleetVarConditionalAccessSCEPURL
	challengeVar := fleet.FleetVarConditionalAccessSCEPChallenge

	var cmdMsg *fleet.SyncMLCmd
	// An admin's upload, already parsed as SyncML by the profile validators; encoding/xml resolves no external entities.
	dec := xml.NewDecoder(bytes.NewReader(bytes.TrimSpace([]byte(contents)))) //nolint:gosec // G709: see above
	urlMissingErr := &fleet.BadRequestError{
		Message: fmt.Sprintf("Variable %q must be in the SCEP certificate's \"ServerURL\" field.", urlVar.WithPrefix()),
	}
	challengeFound, challengeIsVar, serverURLFound := false, false, false
	for {
		if err := dec.Decode(&cmdMsg); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return fmt.Errorf("The payload isn't valid XML: %w", err)
		}
		if cmdMsg == nil {
			break
		}

		for _, cmd := range collectAllSyncMLItems(cmdMsg) {
			if cmd.Target == nil {
				continue
			}
			target := strings.TrimSpace(*cmd.Target)
			dataContent := ""
			if cmd.Data != nil {
				dataContent = cmd.Data.Content
			}

			if containsFleetVar(target, urlVar) || containsFleetVar(target, challengeVar) {
				return &fleet.BadRequestError{Message: "Conditional access Fleet variables must not appear in LocURI target paths."}
			}
			isServerURL := strings.HasSuffix(target, "/Install/ServerURL")
			isChallenge := strings.HasSuffix(target, "/Install/Challenge")
			if !isServerURL && containsFleetVar(dataContent, urlVar) {
				return &fleet.BadRequestError{
					Message: fmt.Sprintf("Variable %q must only be in the SCEP certificate's \"ServerURL\" field.", urlVar.WithPrefix()),
				}
			}
			if !isChallenge && containsFleetVar(dataContent, challengeVar) {
				return &fleet.BadRequestError{
					Message: fmt.Sprintf("Variable %q must only be in the SCEP certificate's \"Challenge\" field.", challengeVar.WithPrefix()),
				}
			}
			if isServerURL {
				if !isFleetVar(dataContent, urlVar) {
					return urlMissingErr
				}
				serverURLFound = true
			}
			if isChallenge {
				challengeFound = true
				challengeIsVar = isFleetVar(dataContent, challengeVar)
				validLiteral := dataContent != "" && microsoft_mdm.IsValidWindowsSCEPChallenge(dataContent)
				if !challengeIsVar && !validLiteral {
					return &fleet.BadRequestError{Message: conditionalAccessChallengeInvalidMsg}
				}
			}
			if strings.HasSuffix(target, fleet.WindowsSCEPSubjectNameSuffix) {
				if err := validateSubjectNameRenewalID(dataContent); err != nil {
					return &fleet.BadRequestError{Message: err.Error()}
				}
			}
		}
	}
	if !serverURLFound {
		return urlMissingErr
	}
	if !challengeFound {
		return &fleet.BadRequestError{Message: conditionalAccessChallengeInvalidMsg}
	}
	// The variable appears at most once, so requiring it as the challenge also keeps it out of the parts of the profile
	// the item checks don't read, such as Meta.
	if conditionalAccessVars.ChallengeFound() && !challengeIsVar {
		return &fleet.BadRequestError{
			Message: fmt.Sprintf("Variable %q must be in the SCEP certificate's \"Challenge\" field.", challengeVar.WithPrefix()),
		}
	}
	return nil
}

// validateWindowsSCEPURLAndChallengePlacement checks that a certificate authority's SCEP URL and challenge variables
// are each in, and only in, their own SCEP node, and that the SubjectName carries the renewal ID in its OU or CN.
func validateWindowsSCEPURLAndChallengePlacement(contents, groupName string, urlVar, challengeVar fleet.FleetVarName) error {
	var cmdMsg *fleet.SyncMLCmd
	dec := xml.NewDecoder(bytes.NewReader(bytes.TrimSpace([]byte(contents))))
	for {
		if err := dec.Decode(&cmdMsg); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return fmt.Errorf("The payload isn't valid XML: %w", err)
		}
		if cmdMsg == nil {
			break
		}

		for _, cmd := range collectAllSyncMLItems(cmdMsg) {
			if cmd.Target == nil {
				continue
			}

			target := strings.TrimSpace(*cmd.Target)

			dataContent := ""
			if cmd.Data != nil {
				dataContent = cmd.Data.Content
			}

			isChallenge := strings.HasSuffix(target, "/Install/Challenge")
			isServerURL := strings.HasSuffix(target, "/Install/ServerURL")
			isSubjectName := strings.HasSuffix(target, fleet.WindowsSCEPSubjectNameSuffix)

			// Verify that each variable appears ONLY in its expected field.
			// This prevents the challenge or URL from being placed in an unexpected field
			// where it could be exfiltrated, since variable replacement is a global string substitution.
			if !isChallenge && containsFleetVar(dataContent, challengeVar) {
				return &fleet.BadRequestError{
					Message: fmt.Sprintf(
						"Variable %q must only be in the SCEP certificate's \"Challenge\" field.", challengeVar.WithPrefix(),
					),
				}
			}
			if !isServerURL && containsFleetVar(dataContent, urlVar) {
				return &fleet.BadRequestError{
					Message: fmt.Sprintf(
						"Variable %q must only be in the SCEP certificate's \"ServerURL\" field.", urlVar.WithPrefix(),
					),
				}
			}

			// Variables must not appear in LocURI target paths.
			if containsFleetVar(target, challengeVar) || containsFleetVar(target, urlVar) {
				return &fleet.BadRequestError{
					Message: groupName + " Fleet variables must not appear in LocURI target paths.",
				}
			}

			// Verify the expected fields contain the correct variables.
			if isChallenge && !isFleetVar(dataContent, challengeVar) {
				return &fleet.BadRequestError{
					Message: fmt.Sprintf(
						"Variable %q must be in the SCEP certificate's \"Challenge\" field.", challengeVar.WithPrefix(),
					),
				}
			}
			if isServerURL && !isFleetVar(dataContent, urlVar) {
				return &fleet.BadRequestError{
					Message: fmt.Sprintf(
						"Variable %q must be in the SCEP certificate's \"ServerURL\" field.", urlVar.WithPrefix(),
					),
				}
			}
			if isSubjectName {
				if err := validateSubjectNameRenewalID(dataContent); err != nil {
					return &fleet.BadRequestError{Message: err.Error()}
				}
			}
		}
	}

	return nil
}

func additionalCustomSCEPValidationForWindowsProfiles(contents string, customSCEPVars *CustomSCEPVarsFound) error {
	if customSCEPVars == nil {
		return nil
	}

	var cmdMsg *fleet.SyncMLCmd
	dec := xml.NewDecoder(bytes.NewReader(bytes.TrimSpace([]byte(contents))))
	for {
		if err := dec.Decode(&cmdMsg); err != nil { // EOF is fine in this case
			if errors.Is(err, io.EOF) {
				break
			}
			return &fleet.BadRequestError{Message: fmt.Sprintf("The payload isn't valid XML: %s", err)}
		}
		if cmdMsg == nil {
			break
		}

		for _, cmd := range collectAllSyncMLItems(cmdMsg) {
			if cmd.Target == nil {
				continue
			}

			target := strings.TrimSpace(*cmd.Target)

			if strings.HasSuffix(target, fleet.WindowsSCEPSubjectNameSuffix) {
				// SubjectName item found, check that it contains the expected renewal ID variable
				if cmd.Data == nil {
					return &fleet.BadRequestError{Message: "SubjectName item is missing data"}
				}

				if err := validateSubjectNameRenewalID(cmd.Data.Content); err != nil {
					return &fleet.BadRequestError{Message: err.Error()}
				}
			}
		}
	}

	return nil
}
