package fleetctl

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"mime"
	"os"
	pathUtils "path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/fleetdm/fleet/v4/pkg/removednames"
	"github.com/fleetdm/fleet/v4/pkg/spec"
	"github.com/fleetdm/fleet/v4/server/fleet"
	maintained_apps "github.com/fleetdm/fleet/v4/server/mdm/maintainedapps"
	"github.com/fleetdm/fleet/v4/server/mdm/msstore"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/service"
	"github.com/ghodss/yaml"
	"github.com/urfave/cli/v2"
)

type SecretWarning struct {
	Filename string
	Key      string
}

type Note struct {
	Filename string
	Note     string
}

type Messages struct {
	SecretWarnings []SecretWarning
	Notes          []Note
}

type Comment struct {
	Filename string
	Comment  string
	Token    string
}

type FileToWrite struct {
	Path    string
	Content map[string]interface{}
}

type Software struct {
	AppStoreId      string
	MaintainedAppID uint
	Slug            string
	Packages        map[uint]SoftwarePackage
}

type SoftwarePackage struct {
	Hash    string
	Comment string
}

type teamToProcess struct {
	ID   *uint
	Team *fleet.Team
	// FileName names both fleets/<FileName>.yml and lib/<FileName>/.
	FileName string
}

const unassignedFileName = "unassigned"

type generateGitopsClient interface {
	GetAppConfig() (*fleet.EnrichedAppConfig, error)
	GetEnrollSecretSpec() (*fleet.EnrollSecretSpec, error)
	ListTeams(query string) ([]fleet.Team, error)
	ListScripts(query string) ([]*fleet.Script, error)
	ListConfigurationProfiles(teamID *uint) ([]*fleet.MDMConfigProfilePayload, error)
	ListDDMAssets(teamID *uint) ([]*fleet.DDMAsset, error)
	GetScriptContents(scriptID uint) ([]byte, error)
	GetProfileContents(profileID string) ([]byte, error)
	GetProfileActivation(profileID string) ([]byte, error)
	DownloadDDMAsset(assetUUID string) ([]byte, error)
	GetEULAMetadata() (*fleet.MDMEULA, error)
	GetEULAContent(token string) ([]byte, error)
	GetWindowsEULAMetadata() (*fleet.MDMEULA, error)
	GetOrgLogoContent(mode fleet.OrgLogoMode) (body []byte, contentType string, err error)
	GetTeam(teamID uint) (*fleet.Team, error)
	ListSoftwareTitles(query string) ([]fleet.SoftwareTitleListResult, error)
	GetSoftwareTitleByID(ID uint, teamID *uint) (*fleet.SoftwareTitle, error)
	GetSoftwareTitleIcon(titleID uint, teamID uint) ([]byte, error)
	GetPolicies(teamID *uint) ([]*fleet.Policy, error)
	GetQueries(teamID *uint, name *string) ([]fleet.Query, error)
	GetLabels(teamID uint) ([]*fleet.LabelSpec, error)
	ListCustomHostVitals(query string) ([]fleet.CustomHostVital, error)
	Me() (*fleet.User, error)
	GetSetupExperienceSoftware(platform string, teamID uint) ([]fleet.SoftwareTitleListResult, error)
	GetBootstrapPackageMetadata(teamID uint, forUpdate bool) (*fleet.MDMAppleBootstrapPackage, error)
	GetSetupExperienceScript(teamID uint) (*fleet.Script, error)
	GetAppleMDMEnrollmentProfile(teamID uint) (*fleet.MDMAppleSetupAssistant, error)
	GetCertificateAuthoritiesSpec(includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error)
	GetMicrosoftGraphCredentials() ([]*fleet.MicrosoftGraphCredentialMetadata, error)
	GetCertificateTemplates(teamID string) ([]*fleet.CertificateTemplateResponseSummary, error)
	ListFleetMaintainedApps(teamID uint) ([]fleet.MaintainedApp, error)
	GetFleetMaintainedApp(id uint) (*fleet.MaintainedApp, error)
	GetVPPTokens() ([]*fleet.VPPTokenDB, error)
	GetPatchDeadlineSettings(teamID uint) (*fleet.PatchDeadlineSettings, error)
}

// Given a struct type and a field name, return the JSON field name.
// If the field has a `renameto` tag, the renameto value (the new canonical name)
// is returned instead of the json tag value (the old/deprecated name).
func jsonFieldName(t reflect.Type, fieldName string) string {
	field, ok := t.FieldByName(fieldName)
	if !ok {
		panic(fieldName + " not found in " + t.Name())
	}

	// Prefer the renameto tag (new canonical name) if it exists, stripping any
	// options like ",inline".
	if renameTo := field.Tag.Get("renameto"); renameTo != "" {
		if name, _, _ := strings.Cut(renameTo, ","); name != "" {
			return name
		}
	}

	tag := field.Tag.Get("json")
	parts := strings.Split(tag, ",")
	name := parts[0]

	if name == "-" || name == "" {
		panic(field.Name + " has no json tag")
	}
	return name
}

// aliasRule is a deprecated JSON key name's replacement, plus the object keys the rename is confined to. An empty scope
// applies the rename at any depth (which is legacy behavior).
type aliasRule struct {
	newKey string
	scope  []string
}

// appliesIn reports whether the rule may rename a key sitting directly inside an object reached through enclosingKey.
func (r aliasRule) appliesIn(enclosingKey string) bool {
	return len(r.scope) == 0 || slices.Contains(r.scope, enclosingKey)
}

// aliasRules maps deprecated JSON key names to their new canonical names.
// Used by replaceAliasKeys and yamlMarshalRenamed to rename keys in serialized output
// for generate_gitops, fleetctl get (via printSpec), and fleetctl apply.
// Derived entirely from spec.DeprecatedGitOpsKeyMappings and spec.RemovedGitOpsKeys using leaf key segments,
// with scopes from spec.DeprecatedGitOpsKeyScopes.
var aliasRules = buildAliasRules()

func buildAliasRules() map[string]aliasRule {
	rules := make(map[string]aliasRule)
	for _, m := range slices.Concat(spec.DeprecatedGitOpsKeyMappings, spec.RemovedGitOpsKeys) {
		if m.NewPath == "" {
			continue
		}
		// Take the last segment of the old and new paths as the leaf key names.
		// Remove any array indicators (e.g. "[]") in case an array key is renamed.
		oldLeaf := m.OldPath
		if i := strings.LastIndex(oldLeaf, "."); i >= 0 {
			oldLeaf = oldLeaf[i+1:]
		}
		oldLeaf = strings.TrimSuffix(oldLeaf, "[]")

		newLeaf := m.NewPath
		if i := strings.LastIndex(newLeaf, "."); i >= 0 {
			newLeaf = newLeaf[i+1:]
		}
		newLeaf = strings.TrimSuffix(newLeaf, "[]")

		rules[oldLeaf] = aliasRule{newKey: newLeaf, scope: spec.DeprecatedGitOpsKeyScopes[oldLeaf]}
	}
	return rules
}

// Replace deprecated keys with their new canonical names.
// If deleteOld is true, the old keys are removed; otherwise both old and new keys are present.
//
// When deleteOld is false and a renamed key's value is a map, the old key keeps
// its original child keys untouched and the new key receives a deep copy with
// children recursively renamed (old child keys removed). This avoids duplicating
// every nested key under both the old and new parent.
func replaceAliasKeys(v any, rules map[string]aliasRule, deleteOld bool) {
	replaceAliasKeysIn(v, rules, deleteOld, "")
}

// replaceAliasKeysIn is replaceAliasKeys with the key of the object enclosing v, which scoped rules are resolved
// against. Values inside an array are reached through the array's own key.
func replaceAliasKeysIn(v any, rules map[string]aliasRule, deleteOld bool, enclosingKey string) {
	switch val := v.(type) {
	case map[string]any:
		if val == nil {
			return
		}
		type rename struct{ oldKey, newKey string }
		var renames []rename
		for k := range val {
			if rule, ok := rules[k]; ok && rule.appliesIn(enclosingKey) {
				renames = append(renames, rename{k, rule.newKey})
			}
		}

		// Track keys whose subtrees we've already fully processed so the
		// general recursion below can skip them.
		handled := make(map[string]bool, len(renames)*2)

		for _, r := range renames {
			if deleteOld {
				val[r.newKey] = val[r.oldKey]
				delete(val, r.oldKey)
			} else if childMap, ok := val[r.oldKey].(map[string]any); ok {
				// Container key: old copy keeps original children,
				// new copy gets a deep copy with children renamed.
				copied := deepCopyAny(childMap).(map[string]any)
				replaceAliasKeysIn(copied, rules, true, r.newKey)
				val[r.newKey] = copied
				handled[r.oldKey] = true
				handled[r.newKey] = true
			} else {
				// Leaf/non-map value: just duplicate the key.
				val[r.newKey] = val[r.oldKey]
			}
		}

		for k, v := range val {
			if handled[k] {
				continue
			}
			replaceAliasKeysIn(v, rules, deleteOld, k)
		}
	case []any:
		for _, item := range val {
			replaceAliasKeysIn(item, rules, deleteOld, enclosingKey)
		}
	}
}

// deepCopyAny returns a deep copy of a value produced by json.Unmarshal
// (maps, slices, and primitives).
func deepCopyAny(v any) any {
	switch val := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(val))
		for k, v := range val {
			m[k] = deepCopyAny(v)
		}
		return m
	case []any:
		s := make([]any, len(val))
		for i, v := range val {
			s[i] = deepCopyAny(v)
		}
		return s
	default:
		return v
	}
}

// yamlMarshalRenamed JSON-marshals v, applies renameto alias rules to the
// resulting map/slice tree, then YAML-marshals the result.
func yamlMarshalRenamed(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var raw any
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	replaceAliasKeys(raw, aliasRules, true)
	return yaml.Marshal(raw)
}

// Given a dot-separated path, return the value at that key in a map.
func getValueAtKey(data map[string]interface{}, path string) (interface{}, bool) {
	// Split the path into parts.
	parts := strings.Split(path, ".")
	var cur interface{} = data

	// Keep traversing the map using the keys in the path.
	for _, key := range parts {
		mp, ok := cur.(map[string]interface{})
		if !ok {
			return nil, false
		}
		cur, ok = mp[key]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

type GenerateGitopsCommand struct {
	Client       generateGitopsClient
	CLI          *cli.Context
	Messages     Messages
	FilesToWrite map[string]interface{}
	Comments     []Comment
	AppConfig    *fleet.EnrichedAppConfig
	SoftwareList map[uint]Software
	ScriptList   map[uint]string

	vppTokens       []*fleet.VPPTokenDB
	vppTokensLoaded bool

	// Excepted types: fleetctl gitops rejects their keys, so they're left out.
	exceptions fleet.GitOpsExceptions
	leftOut    fleet.GitOpsExceptions
}

func generateGitopsCommand() *cli.Command {
	return &cli.Command{
		Name:        "generate-gitops",
		Usage:       "Exports existing Fleet configuration to YAML files to migrate an existing Fleet to GitOps",
		Description: "If you're getting started with GitOps, use `fleetctl new` instead",
		Action:      createGenerateGitopsAction(nil),
		Flags: []cli.Flag{
			configFlag(),
			contextFlag(),
			debugFlag(),
			&cli.BoolFlag{
				Name:  "insecure",
				Usage: "Include enroll secrets, certificate authority secrets, and SSO and end user authentication metadata in plaintext. Enroll secrets excepted from GitOps management are left out. Secrets the Fleet API never returns stay as TODO comments. Don't commit the output.",
				Value: false,
			},
			&cli.StringFlag{
				Name:  "key",
				Usage: "A key to output the config value for.",
			},
			&cli.StringFlag{
				Name:  fleetFlagName,
				Usage: "(Premium only) The fleet to output configuration for.  Omit to export all configuration.  Use 'global' to export global settings, or 'unassigned' to export settings for unassigned hosts.",
			},
			&cli.StringFlag{
				Name:  "dir",
				Usage: "The root directory to write the files to.",
			},
			&cli.BoolFlag{
				Name:  "print",
				Usage: "Output to stdout instead of the specified directory.",
			},
			&cli.BoolFlag{
				Name:  "force",
				Usage: "Overwrite existing files.",
			},
		},
	}
}

// Create the action for the generate-gitops command, using a provided fleetClient.
func createGenerateGitopsAction(fleetClient generateGitopsClient) func(*cli.Context) error {
	return func(c *cli.Context) error {
		// Reject no-team
		if entry, ok := removednames.Find(removednames.KindFlagValue, "--"+fleetFlagName+" "+c.String(fleetFlagName), "fleetctl generate-gitops"); ok {
			return errors.New(entry.Message())
		}
		var err error
		if fleetClient == nil {
			fleetClient, err = clientFromCLI(c)
			if err != nil {
				return err
			}
		}
		cmd := &GenerateGitopsCommand{
			Client:       fleetClient,
			CLI:          c,
			Messages:     Messages{},
			FilesToWrite: make(map[string]interface{}),
			SoftwareList: make(map[uint]Software),
			ScriptList:   make(map[uint]string),
		}
		return cmd.Run()
	}
}

// Execute the actual command.
func (cmd *GenerateGitopsCommand) Run() error {
	// Either "key" or "dir" must be specified.
	if cmd.CLI.String("key") == "" && cmd.CLI.String("dir") == "" {
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "Either --dir or --key must be specified\n")
		return nil
	}
	// But not both.
	if cmd.CLI.String("key") != "" && cmd.CLI.String("dir") != "" {
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "Only one of --dir or --key may be specified\n")
		return nil
	}

	var err error

	// User must be global admin.
	me, err := cmd.Client.Me()
	if err != nil {
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting user: %s\n", err)
		return ErrGeneric
	}
	if me.GlobalRole != nil && *me.GlobalRole != fleet.RoleAdmin {
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "You are not authorized to run this command.  Please contact your administrator.\n")
		return nil
	}

	// Validate directory is empty (or --force is set).
	if cmd.CLI.String("dir") != "" && !cmd.CLI.Bool("print") {
		dir := cmd.CLI.String("dir")
		_, err := os.Stat(dir)
		if err != nil {
			if !os.IsNotExist(err) {
				fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error checking directory: %s\n", err)
				return ErrGeneric
			}
		} else {
			// Check if the directory is empty.
			entries, err := os.ReadDir(dir)
			if err != nil {
				fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error reading directory: %s\n", err)
				return ErrGeneric
			}
			if len(entries) > 0 && !cmd.CLI.Bool("force") {
				fmt.Fprintf(cmd.CLI.App.ErrWriter, "Directory %s is not empty.  Use --force to overwrite.\n", dir)
				return nil
			}
		}
	}

	fmt.Println("Generating GitOps configuration files...")

	cmd.AppConfig, err = cmd.Client.GetAppConfig()
	if err != nil {
		return err
	}
	// Free doesn't enforce exceptions.
	if cmd.AppConfig.License.IsPremium() {
		cmd.exceptions = cmd.AppConfig.GitOpsConfig.Exceptions
	}

	// Gather the list of teams to process, which may include some
	// virtual teams (i.e. global and no-team).
	var teamsToProcess []teamToProcess
	globalTeam := teamToProcess{
		ID: nil,
		Team: &fleet.Team{
			Name: "Global",
		},
	}

	// Only fetch "No Team" configuration if we have a premium license
	var noTeam teamToProcess
	if cmd.AppConfig.License.IsPremium() {
		noTeamData, err := cmd.Client.GetTeam(0)
		if err != nil {
			_, _ = fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting 'Unassigned': %s\n", err)
			return ErrGeneric
		}
		noTeam = teamToProcess{
			ID:       new(uint(0)),
			Team:     noTeamData,
			FileName: unassignedFileName,
		}
	}

	switch {
	case cmd.CLI.String(fleetFlagName) == "global" || !cmd.AppConfig.License.IsPremium():
		teamsToProcess = []teamToProcess{globalTeam}
	case cmd.CLI.String(fleetFlagName) == "unassigned":
		teamsToProcess = []teamToProcess{noTeam}
	default:
		// Get the list of teams.
		teams, err := cmd.Client.ListTeams("")
		if err != nil {
			fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting fleets: %s\n", err)
			return ErrGeneric
		}
		// Assigned from every fleet, so a single-fleet export writes the same
		// file as a full export.
		fileNames := fleetFileNames(teams)
		// If a specific team is requested, find it.
		if selected := cmd.CLI.String(fleetFlagName); selected != "" {
			i := slices.IndexFunc(teams, func(t fleet.Team) bool { return t.Name == selected })
			if i < 0 {
				i = slices.IndexFunc(teams, func(t fleet.Team) bool { return strings.EqualFold(t.Name, selected) })
			}
			if i < 0 {
				selectedFileName := generateFilename(selected)
				i = slices.IndexFunc(teams, func(t fleet.Team) bool { return fileNames[t.ID] == selectedFileName })
			}
			if i >= 0 {
				teamsToProcess = []teamToProcess{{
					ID:       &teams[i].ID,
					Team:     &teams[i],
					FileName: fileNames[teams[i].ID],
				}}
			}
			if len(teamsToProcess) == 0 {
				fmt.Fprintf(cmd.CLI.App.ErrWriter, "Fleet %s not found\n", cmd.CLI.String(fleetFlagName))
				return nil
			}
		} else {
			// Otherwise process all teams, including global and no-team.
			teamsToProcess = make([]teamToProcess, len(teams)+2)
			for i, team := range teams {
				teamsToProcess[i] = teamToProcess{
					ID:       &team.ID,
					Team:     &team,
					FileName: fileNames[team.ID],
				}
			}
			teamsToProcess[len(teams)] = noTeam
			teamsToProcess[len(teams)+1] = globalTeam
		}
	}

	// Iterate over the teams and generate the config files.
	for _, teamToProcess := range teamsToProcess {
		var teamFileName string
		var fileName string
		var team *fleet.Team
		if teamToProcess.ID != nil {
			team = teamToProcess.Team
		}
		// If it's a real team, start the filename with the team name.
		if team != nil {
			displayName := team.Name
			// For the no-team virtual team (ID 0), always output as "Unassigned".
			if team.ID == 0 {
				displayName = "Unassigned"
			}
			teamFileName = teamToProcess.FileName
			fileName = "fleets/" + teamFileName + ".yml"
			cmd.FilesToWrite[fileName] = map[string]interface{}{
				"name": displayName,
			}
		} else {
			fileName = "default.yml"
		}

		// Set mdm to the global config by default.
		// We'll override this for teams other than no-team.
		mdmConfig := fleet.TeamMDM{
			EnableRecoveryLockPassword: cmd.AppConfig.MDM.EnableRecoveryLockPassword.Value,
			HostNameTemplate:           cmd.AppConfig.MDM.HostNameTemplate.Value,
			MacOSUpdates:               cmd.AppConfig.MDM.MacOSUpdates,
			IOSUpdates:                 cmd.AppConfig.MDM.IOSUpdates,
			IPadOSUpdates:              cmd.AppConfig.MDM.IPadOSUpdates,
			TvOSUpdates:                cmd.AppConfig.MDM.TvOSUpdates,
			WindowsUpdates:             cmd.AppConfig.MDM.WindowsUpdates,
			MacOSSetup:                 cmd.AppConfig.MDM.MacOSSetup,
			WindowsSettings:            cmd.AppConfig.MDM.WindowsSettings,
		}

		if team == nil {
			// Generate org settings, agent options and labels for the global config.
			orgSettings, err := cmd.generateOrgSettings()
			if err != nil {
				fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error generating org settings: %s\n", err)
				return ErrGeneric
			}

			cmd.FilesToWrite["default.yml"] = map[string]interface{}{
				"org_settings": orgSettings,
			}

			cmd.FilesToWrite[fileName].(map[string]interface{})["agent_options"] = cmd.AppConfig.AgentOptions

			customHostVitals, err := cmd.generateCustomHostVitals()
			if err != nil {
				fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error generating custom host vitals: %s\n", err)
				return ErrGeneric
			}
			cmd.FilesToWrite[fileName].(map[string]any)["custom_host_vitals"] = customHostVitals
		} else {
			// Generate team settings and agent options for the team (including "No team" with ID 0).
			teamSettings, err := cmd.generateTeamSettings(fileName, team)
			if err != nil {
				fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error generating org settings: %s\n", err)
				return ErrGeneric
			}

			cmd.FilesToWrite[fileName].(map[string]any)["settings"] = teamSettings

			// Only add agent_options for regular teams (not "No Team")
			if team.ID != 0 {
				cmd.FilesToWrite[fileName].(map[string]interface{})["agent_options"] = team.Config.AgentOptions
				mdmConfig = team.Config.MDM
			}
		}

		// Generate labels.
		if team == nil || team.ID != 0 {
			if cmd.exceptions.Labels {
				cmd.leftOut.Labels = true
			} else {
				labels, err := cmd.generateLabels(team)
				if err != nil {
					fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error generating labels: %s\n", err)
					return ErrGeneric
				}
				// nolint:nilaway // we want to include "labels: null" in the output if there are no labels.
				cmd.FilesToWrite[fileName].(map[string]any)["labels"] = labels
			}
		}

		// Generate controls.
		// Only do this on the global team if we're on the free tier.
		if teamToProcess.ID != nil || !cmd.AppConfig.License.IsPremium() {
			controls, err := cmd.generateControls(teamToProcess.ID, teamFileName, &mdmConfig)
			if err != nil {
				fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error generating controls for %s: %s\n", teamFileName, err)
				return ErrGeneric
			}
			cmd.FilesToWrite[fileName].(map[string]interface{})["controls"] = controls
		}

		// Generate software.
		if team != nil && cmd.exceptions.Software {
			cmd.leftOut.Software = true
			if err := cmd.listSoftwareForPolicies(fileName, team.ID); err != nil {
				fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting software for %s: %s\n", teamFileName, err)
				return ErrGeneric
			}
		} else if team != nil {
			software, err := cmd.generateSoftware(
				fileName,
				team.ID,
				teamFileName,
				!cmd.CLI.Bool("print") && (cmd.CLI.String("key") == "" || cmd.CLI.String("key") == "software"),
			)
			if err != nil {
				fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error generating software for %s: %s\n", teamFileName, err)
				return ErrGeneric
			}
			if cmd.AppConfig.License.IsPremium() {
				if software == nil {
					software = map[string]any{}
				}
				deadline, err := cmd.Client.GetPatchDeadlineSettings(team.ID)
				if err != nil {
					fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting patch deadline settings for %s: %s\n", teamFileName, err)
					return ErrGeneric
				}
				// Not fleet.PatchDeadlineSettings, whose fleet_id key gitops rejects.
				software["patch_deadline_settings"] = map[string]any{
					"days": deadline.Days,
					"time": deadline.Time,
				}
			}
			if software == nil {
				cmd.FilesToWrite[fileName].(map[string]interface{})["software"] = nil
			} else {
				cmd.FilesToWrite[fileName].(map[string]interface{})["software"] = software
			}
		}

		// Generate policies.
		policies, err := cmd.generatePolicies(teamToProcess.ID, fileName)
		if err != nil {
			teamName := "global"
			if team != nil {
				teamName = team.Name
			}
			fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error generating policies for fleet %s: %s\n", teamName, err)
			return ErrGeneric
		}
		cmd.FilesToWrite[fileName].(map[string]interface{})["policies"] = policies

		if team == nil || team.ID != 0 {
			// Generate reports (except for on No Team).
			reports, err := cmd.generateQueries(teamToProcess.ID)
			if err != nil {
				teamName := "global"
				if team != nil {
					teamName = team.Name
				}
				fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error generating reports for fleet %s: %s\n", teamName, err)
				return ErrGeneric
			}
			// nolint:nilaway // we want to include "reports: null" in the output if there are no reports.
			cmd.FilesToWrite[fileName].(map[string]any)["reports"] = reports
		}
	}

	// If we're just looking to print out a specific key, attempt to do that now.
	if cmd.CLI.String("key") != "" {
		var fileName string
		// If a team is specified, get the file for that team.
		switch cmd.CLI.String(fleetFlagName) {
		case "global":
			fileName = "default.yml"
		case "":
			fileName = "default.yml"
		case "unassigned":
			fileName = "fleets/" + unassignedFileName + ".yml"
		default:
			// Free ignores --fleet and exports only default.yml.
			fileName = "fleets/" + generateFilename(cmd.CLI.String(fleetFlagName)) + ".yml"
			if teamsToProcess[0].ID != nil {
				fileName = "fleets/" + teamsToProcess[0].FileName + ".yml"
			}
		}

		// Apply renameto tags and marshal/unmarshal the data to standardize the keys.
		b, err := yamlMarshalRenamed(cmd.FilesToWrite[fileName])
		if err != nil {
			fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error marshaling settings: %s\n", err)
			return ErrGeneric
		}
		var data map[string]interface{}
		if err := yaml.Unmarshal(b, &data); err != nil {
			fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error unmarshaling settings: %s\n", err)
			return ErrGeneric
		}
		value, ok := getValueAtKey(data, cmd.CLI.String("key"))
		exception, excepted := cmd.leftOutException(fileName, cmd.CLI.String("key"))
		if !ok {
			if excepted {
				fmt.Fprintln(cmd.CLI.App.ErrWriter, cmd.exceptedNote(exception))
				return nil
			}
			fmt.Fprintf(cmd.CLI.App.ErrWriter, "Key %s not found in %s\n", cmd.CLI.String("key"), fileName)
			return nil
		}
		b, err = yaml.Marshal(value)
		if err != nil {
			fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error marshaling value: %s\n", err)
			return ErrGeneric
		}
		for _, comment := range cmd.Comments {
			if comment.Filename == fileName {
				b = bytes.ReplaceAll(b, []byte(comment.Token), []byte("# "+comment.Comment))
			}
		}
		fmt.Fprintf(cmd.CLI.App.Writer, "%s", string(b))
		if excepted {
			fmt.Fprintln(cmd.CLI.App.ErrWriter, cmd.exceptedNote(exception))
		}
		return nil
	}

	if err := validateOutputPaths(cmd.FilesToWrite); err != nil {
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error: %s\n", err)
		return ErrGeneric
	}

	emptyVal := regexp.MustCompile(`(?m): +(null|""|\[\]|\{\})\s*$`)
	softwareVersion := regexp.MustCompile(`(?m)^([ \t]+version: )([^"\n].*)$`)
	// Add comments to the result.
	for path, fileToWrite := range cmd.FilesToWrite {
		fullPath := fmt.Sprintf("%s/%s", cmd.CLI.String("dir"), path)
		var b []byte
		var err error
		// If the filename ends in .yml, marshal it to YAML.
		if strings.HasSuffix(path, ".yml") {
			b, err = yamlMarshalRenamed(fileToWrite)
			if err != nil {
				fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error marshaling file to write: %s\n", err)
				return ErrGeneric
			}
			for _, comment := range cmd.Comments {
				if comment.Filename == path {
					b = bytes.ReplaceAll(
						b,
						[]byte(comment.Token),
						[]byte("# "+comment.Comment),
					)
				}
			}
			// Replace any empty values with a blank.
			b = emptyVal.ReplaceAll(b, []byte(":"))
			// Unescape any unicode chars added by the YAML marshaler.
			b = unescapeUnicodeU8(b)
			// Keep software versions quoted so YAML treats them as strings (e.g. "10.0" must not become a float).
			b = softwareVersion.ReplaceAll(b, []byte(`${1}"${2}"`))
		} else {
			switch fileToWrite := fileToWrite.(type) {
			case []byte:
				b = fileToWrite
			case string:
				b = []byte(fileToWrite)
			}
		}

		// If --print is set, print the file to stdout.
		if cmd.CLI.Bool("print") {
			fmt.Fprintf(cmd.CLI.App.Writer, "------------------------------------------------------------------\n%s\n------------------------------------------------------------------\n\n%+v\n\n", fullPath, string(b))
		} else {
			// Ensure the dir exists
			err = os.MkdirAll(pathUtils.Dir(fullPath), 0o755)
			if err != nil {
				fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error creating dir %s: %s\n\n", fullPath, err)
				return ErrGeneric
			}
			// Write the file to the output directory.
			err = os.WriteFile(fullPath, b, 0o644)
			if err != nil {
				fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error writing file %s: %s\n\n", fullPath, err)
				return ErrGeneric
			}
		}
	}

	fmt.Fprintf(cmd.CLI.App.Writer, "Config generation complete!\n")
	if len(cmd.Messages.SecretWarnings) > 0 {
		fmt.Fprintf(cmd.CLI.App.Writer, "Sensitive information was redacted in the following places, and will need to be replaced:\n")
		for _, secretWarning := range cmd.Messages.SecretWarnings {
			fmt.Fprintf(cmd.CLI.App.Writer, " • %s: %s\n", secretWarning.Filename, secretWarning.Key)
		}
		fmt.Fprintf(cmd.CLI.App.Writer, "\n")
	}

	if cmd.leftOut.Labels {
		cmd.Messages.Notes = append(cmd.Messages.Notes, Note{Note: cmd.exceptedNote("labels")})
	}
	if cmd.leftOut.Secrets {
		cmd.Messages.Notes = append(cmd.Messages.Notes, Note{Note: cmd.exceptedNote("secrets")})
	}
	if cmd.leftOut.Software {
		cmd.Messages.Notes = append(cmd.Messages.Notes, Note{Note: cmd.exceptedNote("software")})
	}

	if cmd.CLI.String(fleetFlagName) == "global" || cmd.CLI.String(fleetFlagName) == "" {
		cmd.Messages.Notes = append(cmd.Messages.Notes, Note{
			Filename: "default.yml",
			Note:     "Warning: YARA rules are not supported by this tool yet. If you have existing YARA rules, add them to the new default.yml file.",
		})
	}

	if len(cmd.Messages.Notes) > 0 {
		fmt.Fprintf(cmd.CLI.App.Writer, "Other notes:\n")
		for _, note := range cmd.Messages.Notes {
			if note.Filename != "" {
				fmt.Fprintf(cmd.CLI.App.Writer, " • %s: %s\n", note.Filename, note.Note)
			} else {
				fmt.Fprintf(cmd.CLI.App.Writer, " • %s\n", note.Note)
			}
		}
	}

	return nil
}

// Add a comment to a file.  The comment is added as a token in the map, which
// is replaced with the comment when the file is written.
func (cmd *GenerateGitopsCommand) AddComment(filename, comment string) string {
	token := fmt.Sprintf("___GITOPS_COMMENT_%d___", len(cmd.Comments))
	cmd.Comments = append(cmd.Comments, Comment{
		Filename: filename,
		Comment:  comment,
		Token:    token,
	})
	return token
}

// validateOutputPaths checks that each path is one filepath.IsLocal accepts on this OS and has no backslash.
func validateOutputPaths(files map[string]any) error {
	for path := range files {
		if !filepath.IsLocal(path) || strings.Contains(path, `\`) {
			return fmt.Errorf("%q is not a valid path in the output directory", path)
		}
	}
	return nil
}

// singleFileNames returns the file name each script or asset name is exported under. Path separators become "-", and a
// name changed that way is numbered when it matches another, ignoring case as macOS and Windows do; other characters are
// kept, because fleetctl gitops reads the name back from the file name.
func singleFileNames(names []string) []string {
	taken := make(map[string]struct{}, len(names))
	for _, name := range names {
		taken[strings.ToLower(name)] = struct{}{}
	}
	separators := strings.NewReplacer("/", "-", `\`, "-")
	fileNames := make([]string, len(names))
	for i, name := range names {
		fileNames[i] = name
		mapped := separators.Replace(name)
		if mapped == name {
			continue
		}
		ext := filepath.Ext(mapped)
		base := strings.TrimSuffix(mapped, ext)
		for n := 2; ; n++ {
			if _, ok := taken[strings.ToLower(mapped)]; !ok {
				break
			}
			mapped = fmt.Sprintf("%s-%d%s", base, n, ext)
		}
		taken[strings.ToLower(mapped)] = struct{}{}
		fileNames[i] = mapped
	}
	return fileNames
}

var footguns = []rune{'/', '\\', ':', '*', '?', '"', '<', '>', '|'}

// maxFileNameBase leaves room under the usual 255-byte file name limit for the
// suffixes added to a generated name (platform, number, "-preinstallquery.yml").
const maxFileNameBase = 200

// Given a name, generate a filename by replacing spaces with dashes and
// removing any non-alphanumeric characters.
func generateFilename(name string) string {
	fileName := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			return unicode.ToLower(r)
		case unicode.IsSpace(r):
			return '-'
		// replace common footguns with unique letters.
		case slices.Contains(footguns, r):
			return rune('a' + slices.Index(footguns, r))
		// bail on control characters
		case r < 0x20:
			panic("Cannot process filename " + name + " because it has control characters in it.")
		default:
			return r
		}
	}, name)
	// Strip any leading/trailing dashes using regex.
	fileName = strings.Trim(fileName, "-")
	return truncateFileName(fileName, name)
}

// truncateFileName cuts an over-long file name, adding a hash of name so that
// names sharing the kept prefix don't end up in the same file.
func truncateFileName(fileName, name string) string {
	if len(fileName) <= maxFileNameBase {
		return fileName
	}
	sum := sha256.Sum256([]byte(name))
	suffix := fmt.Sprintf("-%x", sum[:4])
	// ToValidUTF8 drops the character the cut may have split.
	return strings.ToValidUTF8(fileName[:maxFileNameBase-len(suffix)], "") + suffix
}

// uniqueFilename numbers fileName ("a-b-2.xml") when it's already taken:
// distinct names can sanitize alike ("A B" and "a-b"), and since each YAML
// entry carries its own name, a shared file would apply one profile's
// contents under both names.
func uniqueFilename(fileName string, taken map[string]bool) string {
	ext := filepath.Ext(fileName)
	base := strings.TrimSuffix(fileName, ext)
	candidate := fileName
	for i := 2; taken[candidate]; i++ {
		candidate = fmt.Sprintf("%s-%d%s", base, i, ext)
	}
	taken[candidate] = true
	return candidate
}

// fleetFileNames gives each fleet a distinct file name, since distinct names can
// sanitize alike ("Mac/Win" and "Macawin"). The lowest ID keeps the sanitized
// name, so a newer fleet is the one numbered. No fleet can take Unassigned's
// file or no-team.yml, which fleetctl gitops rejects.
func fleetFileNames(teams []fleet.Team) map[uint]string {
	order := make([]int, len(teams))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int { return cmp.Compare(teams[a].ID, teams[b].ID) })
	taken := map[string]bool{unassignedFileName + ".yml": true, "no-team.yml": true}
	names := make(map[uint]string, len(teams))
	// Sanitized names go first, so a numbered name ("macawin-2") can't take the
	// file of a fleet that sanitizes to it ("Macawin-2").
	for _, i := range order {
		if fileName := generateFilename(teams[i].Name) + ".yml"; !taken[fileName] {
			taken[fileName] = true
			names[teams[i].ID] = strings.TrimSuffix(fileName, ".yml")
		}
	}
	for _, i := range order {
		if _, ok := names[teams[i].ID]; !ok {
			names[teams[i].ID] = strings.TrimSuffix(uniqueFilename(generateFilename(teams[i].Name)+".yml", taken), ".yml")
		}
	}
	return names
}

func scriptExtensionForPlatform(platform string) string {
	if platform == "windows" {
		return ".ps1"
	}
	return ".sh"
}

var isJSON = regexp.MustCompile(`^\s*\{`)

// Generate a filename for a profile based on its name and contents.
func generateProfileFilename(profile *fleet.MDMConfigProfilePayload, profileContentsString string) string {
	fileName := generateFilename(profile.Name)
	switch profile.Platform {
	case "darwin":
		if isJSON.MatchString(profileContentsString) {
			fileName += ".json"
		} else {
			fileName += ".mobileconfig"
		}
	case "windows":
		fileName += ".xml"
	case "android":
		fileName += ".json"
	default:
		fmt.Fprintf(os.Stderr, "Warning: unknown profile platform %s for profile %s, skipping\n", profile.Platform, profile.Name)
		return ""
	}
	return fileName
}

func (cmd *GenerateGitopsCommand) generateOrgSettings() (orgSettings map[string]interface{}, err error) {
	t := reflect.TypeOf(fleet.EnrichedAppConfig{})

	webhookSettings, err := webhookSettingsMap(cmd.AppConfig.WebhookSettings)
	if err != nil {
		return nil, err
	}

	orgInfo, err := cmd.generateOrgInfo()
	if err != nil {
		return nil, err
	}

	orgSettings = map[string]interface{}{
		jsonFieldName(t, "ActivityExpirySettings"): cmd.AppConfig.ActivityExpirySettings,
		jsonFieldName(t, "Features"):               cmd.AppConfig.Features,
		jsonFieldName(t, "FleetDesktop"):           cmd.AppConfig.FleetDesktop,
		jsonFieldName(t, "HostExpirySettings"):     cmd.AppConfig.HostExpirySettings,
		jsonFieldName(t, "OrgInfo"):                orgInfo,
		jsonFieldName(t, "ServerSettings"):         cmd.AppConfig.ServerSettings,
		jsonFieldName(t, "WebhookSettings"):        webhookSettings,
	}

	integrations, err := cmd.generateIntegrations("default.yml", &GlobalOrTeamIntegrations{GlobalIntegrations: &cmd.AppConfig.Integrations})
	if err != nil {
		return nil, err
	}
	orgSettings[jsonFieldName(t, "Integrations")] = integrations

	certificateAuthorities, err := cmd.generateCertificateAuthorities("default.yml")
	if err != nil {
		return nil, err
	}
	orgSettings["certificate_authorities"] = certificateAuthorities // TODO(hca): Ask Scott about jsonFieldName usage

	var graphCreds []*fleet.MicrosoftGraphCredentialMetadata
	if cmd.AppConfig.License.IsPremium() {
		graphCreds, err = cmd.Client.GetMicrosoftGraphCredentials()
		if err != nil {
			return nil, err
		}
	}
	if len(graphCreds) > 0 {
		credT := reflect.TypeFor[fleet.MicrosoftGraphCredential]()
		creds := make([]map[string]any, 0, len(graphCreds))
		for _, cred := range graphCreds {
			creds = append(creds, map[string]any{
				jsonFieldName(credT, "TenantID"):     cred.TenantID,
				jsonFieldName(credT, "ClientID"):     cred.ClientID,
				jsonFieldName(credT, "ClientSecret"): cmd.AddComment("default.yml", "TODO: Add your Microsoft Graph client secret here"),
			})
			cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
				Filename: "default.yml",
				Key:      "microsoft_graph_credentials.client_secret",
			})
		}
		orgSettings["microsoft_graph_credentials"] = creds
	}

	if aiProvider := cmd.AppConfig.AIProvider; aiProvider.Configured() {
		aiT := reflect.TypeFor[fleet.AIProviderSettings]()
		orgSettings[jsonFieldName(t, "AIProvider")] = map[string]any{
			jsonFieldName(aiT, "Provider"):  aiProvider.Provider,
			jsonFieldName(aiT, "APIKey"):    cmd.AddComment("default.yml", "TODO: Add your AI provider API key here"),
			jsonFieldName(aiT, "LowModel"):  aiProvider.LowModel,
			jsonFieldName(aiT, "HighModel"): aiProvider.HighModel,
		}
		cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
			Filename: "default.yml",
			Key:      "ai_provider.api_key",
		})
	}

	mdm, err := cmd.generateMDM(&cmd.AppConfig.MDM)
	if err != nil {
		return nil, err
	}
	orgSettings[jsonFieldName(t, "MDM")] = mdm

	yaraRules, err := cmd.generateYaraRules(cmd.AppConfig.YaraRules)
	if err != nil {
		return nil, err
	}
	orgSettings[jsonFieldName(t, "YaraRules")] = yaraRules

	switch {
	case cmd.exceptions.Secrets:
		cmd.leftOut.Secrets = true
	case cmd.CLI.Bool("insecure"):
		// If --insecure is set, add real secrets.
		enrollSecrets, err := cmd.Client.GetEnrollSecretSpec()
		if err != nil {
			return nil, err
		}
		secrets := make([]map[string]string, len(enrollSecrets.Secrets))
		for i, spec := range enrollSecrets.Secrets {
			secrets[i] = map[string]string{"secret": spec.Secret}
		}
		orgSettings["secrets"] = secrets
	default:
		orgSettings["secrets"] = []map[string]string{{"secret": cmd.AddComment("default.yml", "TODO: Add your enroll secrets here")}}
		cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
			Filename: "default.yml",
			Key:      "org_settings.secrets",
		})
	}

	if orgSettings[jsonFieldName(t, "SSOSettings")], err = cmd.generateSSOSettings(cmd.AppConfig.SSOSettings); err != nil {
		return nil, err
	}

	gitOpsT := reflect.TypeFor[fleet.GitOpsConfig]()
	orgSettings[jsonFieldName(t, "GitOpsConfig")] = map[string]any{
		jsonFieldName(gitOpsT, "GitopsModeEnabled"): cmd.AppConfig.GitOpsConfig.GitopsModeEnabled,
		jsonFieldName(gitOpsT, "RepositoryURL"):     cmd.AppConfig.GitOpsConfig.RepositoryURL,
	}

	// Not returned to every role; left out then rather than exported as empty.
	if cmd.AppConfig.SMTPSettings != nil {
		orgSettings[jsonFieldName(t, "SMTPSettings")] = cmd.generateSMTPSettings(cmd.AppConfig.SMTPSettings)
	}

	return orgSettings, nil
}

func (cmd *GenerateGitopsCommand) generateSMTPSettings(smtpSettings *fleet.SMTPSettings) map[string]any {
	t := reflect.TypeFor[fleet.SMTPSettings]()
	result := map[string]any{
		jsonFieldName(t, "SMTPEnabled"):              smtpSettings.SMTPEnabled,
		jsonFieldName(t, "SMTPSenderAddress"):        smtpSettings.SMTPSenderAddress,
		jsonFieldName(t, "SMTPServer"):               smtpSettings.SMTPServer,
		jsonFieldName(t, "SMTPPort"):                 smtpSettings.SMTPPort,
		jsonFieldName(t, "SMTPAuthenticationType"):   smtpSettings.SMTPAuthenticationType,
		jsonFieldName(t, "SMTPUserName"):             smtpSettings.SMTPUserName,
		jsonFieldName(t, "SMTPPassword"):             "",
		jsonFieldName(t, "SMTPEnableTLS"):            smtpSettings.SMTPEnableTLS,
		jsonFieldName(t, "SMTPAuthenticationMethod"): smtpSettings.SMTPAuthenticationMethod,
		jsonFieldName(t, "SMTPDomain"):               smtpSettings.SMTPDomain,
		jsonFieldName(t, "SMTPVerifySSLCerts"):       smtpSettings.SMTPVerifySSLCerts,
		jsonFieldName(t, "SMTPEnableStartTLS"):       smtpSettings.SMTPEnableStartTLS,
	}
	// The API only ever returns the password masked, so it can't be exported.
	if smtpSettings.SMTPPassword != "" {
		result[jsonFieldName(t, "SMTPPassword")] = cmd.AddComment("default.yml", "TODO: Add your SMTP password here")
		cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
			Filename: "default.yml",
			Key:      "smtp_settings.password",
		})
	}
	return result
}

func (cmd *GenerateGitopsCommand) generateSSOSettings(ssoSettings *fleet.SSOSettings) (map[string]interface{}, error) {
	if ssoSettings == nil {
		return map[string]any{}, nil
	}

	t := reflect.TypeOf(fleet.SSOSettings{})
	result := map[string]interface{}{
		jsonFieldName(t, "EnableSSO"):         ssoSettings.EnableSSO,
		jsonFieldName(t, "IDPName"):           ssoSettings.IDPName,
		jsonFieldName(t, "IDPImageURL"):       ssoSettings.IDPImageURL,
		jsonFieldName(t, "EntityID"):          ssoSettings.EntityID,
		jsonFieldName(t, "Metadata"):          ssoSettings.Metadata,
		jsonFieldName(t, "MetadataURL"):       ssoSettings.MetadataURL,
		jsonFieldName(t, "EnableSSOIdPLogin"): ssoSettings.EnableSSOIdPLogin,
		jsonFieldName(t, "SSOServerURL"):      ssoSettings.SSOServerURL,
	}
	if cmd.AppConfig.License.IsPremium() {
		result[jsonFieldName(t, "EnableJITProvisioning")] = ssoSettings.EnableJITProvisioning
	}
	if !cmd.CLI.Bool("insecure") {
		if ssoSettings.Metadata != "" {
			result[jsonFieldName(t, "Metadata")] = cmd.AddComment("default.yml", "TODO: Add your SSO metadata here")
			cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
				Filename: "default.yml",
				Key:      "org_settings.sso_settings.metadata",
			})

		}
		if ssoSettings.MetadataURL != "" {
			result[jsonFieldName(t, "MetadataURL")] = cmd.AddComment("default.yml", "TODO: Add your SSO metadata URL here")
			cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
				Filename: "default.yml",
				Key:      "org_settings.sso_settings.metadata_url",
			})
		}
	}
	return result, nil
}

type GlobalOrTeamIntegrations struct {
	GlobalIntegrations *fleet.Integrations     `json:"global_integrations,omitempty"`
	TeamIntegrations   *fleet.TeamIntegrations `json:"team_integrations,omitempty"` //nolint:apiparamcheck // internal routing key, not emitted to user
}

func (cmd *GenerateGitopsCommand) generateIntegrations(filePath string, integrations *GlobalOrTeamIntegrations) (map[string]interface{}, error) {
	// Rather than crawling through the whole struct, we'll marshall/unmarshall it
	// to get the keys we want.
	b, err := yaml.Marshal(integrations)
	if err != nil {
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error marshaling integrations: %s\n", err)
		return nil, err
	}
	var result map[string]interface{}
	if err := yaml.Unmarshal(b, &result); err != nil {
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error unmarshaling integrations: %s\n", err)
		return nil, err
	}
	if result["global_integrations"] != nil {
		result = result["global_integrations"].(map[string]interface{})

		// Omit premium-only integrations so the generated free-tier GitOps is valid on reapply.
		if !cmd.AppConfig.License.IsPremium() {
			delete(result, "google_workspace")
			delete(result, "google_conditional_access")
			delete(result, "entra_conditional_access")
		}
	} else {
		result = result["team_integrations"].(map[string]interface{})

		// We currently don't support configuring Jira and Zendesk integrations on the team.
		// https://github.com/fleetdm/fleet/issues/20287
		delete(result, "jira")
		delete(result, "zendesk")

		// Team integrations don't have secrets right now, so just return as-is.
		return result, nil
	}
	// GET /config always masks these, so even insecure mode only gets a placeholder.
	if googleCalendar, ok := result["google_calendar"]; ok && googleCalendar != nil {
		for _, intg := range googleCalendar.([]any) {
			intgMap := intg.(map[string]any)
			if _, ok := intgMap["api_key_json"]; ok {
				intgMap["api_key_json"] = cmd.AddComment(filePath, "TODO: Add your Google Calendar API key JSON here")
				cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
					Filename: "default.yml",
					Key:      "integrations.google_calendar.api_key_json",
				})
			}
		}
	}
	if jira, ok := result["jira"]; ok && jira != nil {
		for _, intg := range jira.([]any) {
			intg.(map[string]any)["api_token"] = cmd.AddComment(filePath, "TODO: Add your Jira API token here")
			cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
				Filename: "default.yml",
				Key:      "integrations.jira.api_token",
			})
		}
	}
	if zendesk, ok := result["zendesk"]; ok && zendesk != nil {
		for _, intg := range zendesk.([]any) {
			intg.(map[string]any)["api_token"] = cmd.AddComment(filePath, "TODO: Add your Zendesk API token here")
			cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
				Filename: "default.yml",
				Key:      "integrations.zendesk.api_token",
			})
		}
	}
	if googleWorkspace, ok := result["google_workspace"]; ok && googleWorkspace != nil {
		for _, intg := range googleWorkspace.([]any) {
			intgMap := intg.(map[string]any)
			if _, ok := intgMap["api_key_json"]; ok {
				intgMap["api_key_json"] = cmd.AddComment(filePath, "TODO: Add your Google Workspace API key JSON here")
				cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
					Filename: "default.yml",
					Key:      "integrations.google_workspace.api_key_json",
				})
			}
		}
	}
	// The key is never exportable, so even insecure mode only gets a placeholder.
	if gca, ok := result["google_conditional_access"].(map[string]any); ok {
		if _, ok := gca["api_key_json"]; ok {
			gca["api_key_json"] = cmd.AddComment(filePath, "TODO: Add your Google service account key JSON here")
			cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
				Filename: "default.yml",
				Key:      "integrations.google_conditional_access.api_key_json",
			})
		}
	}

	return result, nil
}

func (cmd *GenerateGitopsCommand) generateCertificateAuthorities(filePath string) (map[string]interface{}, error) {
	// TODO(hca): Implement this!
	if filePath != "default.yml" {
		// TODO(hca): confirm desired behavior
		return nil, errors.New("certificate authorities are only supported in the default yaml")
	}

	// // TODO(hca): Confirm that we still want users to be able to extract their CA information via
	// // generate gitops if their license is downgraded.
	// if !cmd.AppConfig.License.IsPremium() {
	// 	return map[string]interface{}{}, nil
	// }

	includeSecrets := cmd.CLI.Bool("insecure")

	// Get the certificate authorities spec
	cas, err := cmd.Client.GetCertificateAuthoritiesSpec(includeSecrets)
	if err != nil {
		return nil, err
	}

	// Rather than crawling through the whole struct, we'll marshall/unmarshall it
	// to get the keys we want.
	b, err := yaml.Marshal(cas)
	if err != nil {
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error marshaling certificate authorities: %s\n", err)
		return nil, err
	}
	var result map[string]interface{}
	if err := yaml.Unmarshal(b, &result); err != nil {
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error unmarshaling certificate authorities: %s\n", err)
		return nil, err
	}

	if !includeSecrets {
		if digicert, ok := result["digicert"]; ok && digicert != nil {
			for _, intg := range digicert.([]interface{}) {
				intg.(map[string]interface{})["api_token"] = cmd.AddComment(filePath, "TODO: Add your Digicert API token here")
				cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
					Filename: "default.yml",
					Key:      "certificate_authorities.digicert.api_token",
				})
			}
		}
		if ndes_scep_proxy, ok := result["ndes_scep_proxy"]; ok && ndes_scep_proxy != nil {
			ndes_scep_proxy.(map[string]interface{})["password"] = cmd.AddComment(filePath, "TODO: Add your NDES SCEP proxy password here")
			cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
				Filename: "default.yml",
				Key:      "certificate_authorities.ndes_scep_proxy.password",
			})
		}
		if custom_scep_proxy, ok := result["custom_scep_proxy"]; ok && custom_scep_proxy != nil {
			for _, intg := range custom_scep_proxy.([]interface{}) {
				intg.(map[string]interface{})["challenge"] = cmd.AddComment(filePath, "TODO: Add your custom SCEP proxy challenge here")
				cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
					Filename: "default.yml",
					Key:      "certificate_authorities.custom_scep_proxy.challenge",
				})
			}
		}
		if hydrant, ok := result["hydrant"]; ok && hydrant != nil {
			for _, intg := range hydrant.([]interface{}) {
				intg.(map[string]interface{})["client_secret"] = cmd.AddComment(filePath, "TODO: Add your Hydrant client secret here")
				cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
					Filename: "default.yml",
					Key:      "certificate_authorities.hydrant.client_secret",
				})
			}
		}
		if estCA, ok := result["custom_est_proxy"]; ok && estCA != nil {
			for _, intg := range estCA.([]any) {
				intg.(map[string]interface{})["password"] = cmd.AddComment(filePath, "TODO: Add your EST password here")
				cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
					Filename: "default.yml",
					Key:      "certificate_authorities.custom_est_proxy.password",
				})
			}
		}
		if smallstep, ok := result["smallstep"]; ok && smallstep != nil {
			for _, intg := range smallstep.([]interface{}) {
				intg.(map[string]interface{})["password"] = cmd.AddComment(filePath, "TODO: Add your Smallstep password here")
				cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
					Filename: "default.yml",
					Key:      "certificate_authorities.smallstep.password",
				})

				intg.(map[string]interface{})["username"] = cmd.AddComment(filePath, "TODO: Add your Smallstep username here")
				cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
					Filename: "default.yml",
					Key:      "certificate_authorities.smallstep.username",
				})
			}
		}
		if googleCAS, ok := result["google_cas"]; ok && googleCAS != nil {
			for _, intg := range googleCAS.([]any) {
				intg.(map[string]any)["api_key_json"] = cmd.AddComment(filePath, "TODO: Add your Google CAS service account key JSON here")
				cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
					Filename: "default.yml",
					Key:      "certificate_authorities.google_cas.api_key_json",
				})
			}
		}
	}

	// The client certificate and key are stored apart from their PKCS#12, so it can't be exported, even with secrets.
	if ejbcaCAs, ok := result["ejbca"]; ok && ejbcaCAs != nil {
		for _, intg := range ejbcaCAs.([]any) {
			intg.(map[string]any)["client_p12"] = cmd.AddComment(filePath, "TODO: Add your EJBCA client certificate PKCS#12 (base64) here")
			intg.(map[string]any)["password"] = cmd.AddComment(filePath, "TODO: Add your EJBCA client certificate PKCS#12 password here")
			for _, key := range []string{"client_p12", "password"} {
				cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
					Filename: "default.yml",
					Key:      "certificate_authorities.ejbca." + key,
				})
			}
		}
	}

	return result, nil
}

// generateOrgInfo returns OrgInfo as a map so we can swap a Fleet-hosted
// logo URL for a path key plus an exported file. External URLs flow through
// unchanged.
func (cmd *GenerateGitopsCommand) generateOrgInfo() (map[string]any, error) {
	raw, err := json.Marshal(cmd.AppConfig.OrgInfo)
	if err != nil {
		return nil, fmt.Errorf("marshalling org_info: %w", err)
	}
	orgInfo := map[string]any{}
	if err := json.Unmarshal(raw, &orgInfo); err != nil {
		return nil, fmt.Errorf("unmarshalling org_info: %w", err)
	}

	if err := cmd.exportFleetHostedLogo(orgInfo, fleet.OrgLogoModeLight,
		cmd.AppConfig.OrgInfo.OrgLogoURLLightMode,
		"org_logo_path_light_mode", "org_logo_url_light_mode"); err != nil {
		return nil, err
	}
	if err := cmd.exportFleetHostedLogo(orgInfo, fleet.OrgLogoModeDark,
		cmd.AppConfig.OrgInfo.OrgLogoURLDarkMode,
		"org_logo_path_dark_mode", "org_logo_url_dark_mode"); err != nil {
		return nil, err
	}
	return orgInfo, nil
}

// exportFleetHostedLogo, when the given URL points at the Fleet logo serving
// endpoint, downloads the logo bytes, writes them to lib/org_logo/<mode>.<ext>,
// and rewrites the orgInfo map to reference the file via pathKey instead of
// the URL key. External URLs are left untouched.
func (cmd *GenerateGitopsCommand) exportFleetHostedLogo(
	orgInfo map[string]any, mode fleet.OrgLogoMode, urlValue string,
	pathKey, urlKey string,
) error {
	if !fleet.IsFleetHostedLogoURL(urlValue) {
		return nil
	}
	body, contentType, err := cmd.Client.GetOrgLogoContent(mode)
	if err != nil {
		// Server reports a Fleet-hosted URL but no blob is stored. Leave
		// the URL keys in place so the user can investigate; the rest of
		// the export should still succeed.
		if service.IsNotFoundErr(err) {
			fmt.Fprintf(cmd.CLI.App.ErrWriter,
				"warning: org logo for %s mode references Fleet but no logo content was found; leaving URL as-is\n", mode)
			return nil
		}
		return fmt.Errorf("fetching org logo (%s): %w", mode, err)
	}
	ext, err := orgLogoExtFromContentType(contentType)
	if err != nil {
		return fmt.Errorf("org logo (%s): %w", mode, err)
	}
	fileName := fmt.Sprintf("lib/org_logo/%s%s", mode, ext)
	cmd.FilesToWrite[fileName] = string(body)

	orgInfo[pathKey] = fmt.Sprintf("./%s", fileName)
	delete(orgInfo, urlKey)
	return nil
}

func orgLogoExtFromContentType(contentType string) (string, error) {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return "", fmt.Errorf("parsing logo Content-Type %q: %w", contentType, err)
	}
	switch mediaType {
	case "image/png":
		return ".png", nil
	case "image/jpeg":
		return ".jpg", nil
	case "image/webp":
		return ".webp", nil
	case "image/svg+xml":
		return ".svg", nil
	}
	return "", fmt.Errorf("unsupported logo Content-Type %q (expected image/png, image/jpeg, image/webp, or image/svg+xml)", mediaType)
}

func (cmd *GenerateGitopsCommand) generateEULA() (string, error) {
	return cmd.writeEULA("eula", fleet.MDMEULADefaultDarwinFileName, "macos-", cmd.Client.GetEULAMetadata, cmd.Client.GetEULAContent)
}

func (cmd *GenerateGitopsCommand) generateWindowsEULA() (string, error) {
	return cmd.writeEULA("Windows EULA", "terms.md", "windows-", cmd.Client.GetWindowsEULAMetadata, cmd.Client.GetEULAContent)
}

// writeEULA adds an uploaded EULA, macOS or Windows, to lib/eula and returns
// its path for the YAML, or "" when none is uploaded.
// maxExportedNameBytes leaves room for a collision prefix under the 255-byte
// limit common file systems put on a file name.
const maxExportedNameBytes = 200

// portableFileName reports whether an exported file can keep name on macOS,
// Linux and Windows. Windows also refuses its reserved device names, with any
// extension, and names ending in a dot.
func portableFileName(name string) bool {
	if name == "" || len(name) > maxExportedNameBytes || strings.HasSuffix(name, ".") {
		return false
	}
	stem, _, _ := strings.Cut(name, ".")
	switch stem = strings.ToUpper(strings.TrimRight(stem, " ")); {
	case stem == "CON" || stem == "PRN" || stem == "AUX" || stem == "NUL":
		return false
	case len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '0' && stem[3] <= '9':
		return false
	}
	return true
}

func (cmd *GenerateGitopsCommand) writeEULA(
	label, defaultName, collisionPrefix string,
	getMetadata func() (*fleet.MDMEULA, error),
	getContent func(token string) ([]byte, error),
) (string, error) {
	metadata, err := getMetadata()
	if err != nil {
		// not found is OK, it means the user has not uploaded one yet.
		if service.IsNotFoundErr(err) {
			return "", nil
		}
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting %s metadata: %s\n", label, err)
		return "", err
	}

	content, err := getContent(metadata.Token)
	if err != nil {
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting %s contents: %s\n", label, err)
		return "", err
	}

	// The stored name is whatever the uploader sent, so keep only its last
	// element: a path in it would write outside the output directory.
	name := fleet.SanitizeEULAFileName(metadata.Name)
	// Characters Windows rejects in file names would fail the write there.
	name = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"|?*`, r) {
			return '-'
		}
		return r
	}, name)
	if !portableFileName(name) {
		name = defaultName
	}
	fileName := "lib/eula/" + name
	// Both EULAs go to the same folder; keep both when their names match,
	// ignoring case as macOS and Windows file systems do.
	for existing := range cmd.FilesToWrite {
		if strings.EqualFold(existing, fileName) {
			fileName = "lib/eula/" + collisionPrefix + name
			break
		}
	}
	cmd.FilesToWrite[fileName] = string(content)
	return "./" + fileName, nil
}

// getVPPTokens fetches the VPP tokens once and caches them.
func (cmd *GenerateGitopsCommand) getVPPTokens() ([]*fleet.VPPTokenDB, error) {
	if !cmd.vppTokensLoaded {
		tokens, err := cmd.Client.GetVPPTokens()
		if err != nil {
			fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error fetching VPP tokens: %s\n", err)
			return nil, err
		}
		cmd.vppTokens, cmd.vppTokensLoaded = tokens, true
	}
	return cmd.vppTokens, nil
}

// vppTokenCount returns how many VPP tokens are available to the fleet.
func (cmd *GenerateGitopsCommand) vppTokenCount(teamID uint) (int, error) {
	tokens, err := cmd.getVPPTokens()
	if err != nil {
		return 0, err
	}
	count := 0
	for _, t := range tokens {
		if t.AvailableToTeam(teamID) {
			count++
		}
	}
	return count, nil
}

func (cmd *GenerateGitopsCommand) generateMDM(mdm *fleet.MDM) (map[string]interface{}, error) {
	t := reflect.TypeFor[spec.GitOpsMDM]()
	result := map[string]interface{}{
		jsonFieldName(t, "AppleServerURL"):        mdm.AppleServerURL,
		jsonFieldName(t, "EndUserAuthentication"): mdm.EndUserAuthentication,
	}
	if cmd.AppConfig.License.IsPremium() {
		result[jsonFieldName(t, "AppleBusinessManager")] = mdm.AppleBusinessManager
		result[jsonFieldName(t, "WindowsAutomaticEnrollment")] = mdm.WindowsAutomaticEnrollment
		vppTokens, err := cmd.getVPPTokens()
		if err != nil {
			return nil, err
		}
		var vppConfig []fleet.MDMAppleVolumePurchasingProgramInfo
		for _, token := range vppTokens {
			teamNames := make([]string, 0, len(token.Teams))
			for _, team := range token.Teams {
				teamNames = append(teamNames, team.Name)
			}
			// Write "All fleets" for a token assigned to all fleets, it has no fleet names to list
			if token.Teams != nil && len(token.Teams) == 0 {
				teamNames = []string{fleet.DisplayNameAllTeams}
			}
			vppConfig = append(vppConfig, fleet.MDMAppleVolumePurchasingProgramInfo{
				Location: token.Location,
				Teams:    teamNames,
			})
		}
		result[jsonFieldName(t, "VolumePurchasingProgram")] = vppConfig

		var eulaPath string
		if cmd.AppConfig.MDM.EnabledAndConfigured {
			var err error
			eulaPath, err = cmd.generateEULA()
			if err != nil {
				fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error generating EULA: %s\n", err)
				return nil, err
			}
		}
		result[jsonFieldName(t, "EndUserLicenseAgreement")] = eulaPath

		var windowsEULAPath string
		if cmd.AppConfig.MDM.WindowsEnabledAndConfigured {
			var err error
			windowsEULAPath, err = cmd.generateWindowsEULA()
			if err != nil {
				return nil, err
			}
		}
		result[jsonFieldName(t, "WindowsEULA")] = windowsEULAPath
	}

	if !cmd.CLI.Bool("insecure") {
		if auth, ok := result[jsonFieldName(t, "EndUserAuthentication")]; ok {
			endUserAuth := auth.(fleet.MDMEndUserAuthentication)
			if endUserAuth.Metadata != "" {
				endUserAuth.Metadata = cmd.AddComment("default.yml", "TODO: Add your MDM end user auth metadata here")
				cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
					Filename: "default.yml",
					Key:      "mdm.end_user_authentication.metadata",
				})
			}
			if endUserAuth.MetadataURL != "" {
				endUserAuth.MetadataURL = cmd.AddComment("default.yml", "TODO: Add your MDM end user auth metadata URL here")
				cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
					Filename: "default.yml",
					Key:      "mdm.end_user_authentication.metadata_url",
				})
			}
			result[jsonFieldName(t, "EndUserAuthentication")] = endUserAuth
		}
	}
	return result, nil
}

func (cmd *GenerateGitopsCommand) generateYaraRules(yaraRules []fleet.YaraRule) (map[string]interface{}, error) {
	// TODC -- come up with a way to export Yara rules.
	return map[string]interface{}{}, nil
}

func (cmd *GenerateGitopsCommand) generateTeamSettings(filePath string, team *fleet.Team) (teamSettings map[string]interface{}, err error) {
	t := reflect.TypeOf(fleet.TeamConfig{})

	// For "No Team" (team ID 0), only include webhook settings
	// Note: Jira/Zendesk integrations are not supported at the team level (including No Team)
	// See https://github.com/fleetdm/fleet/issues/20287
	webhookSettings, err := webhookSettingsMap(team.Config.WebhookSettings)
	if err != nil {
		return nil, err
	}

	if team.ID == 0 {
		// Only include failing_policies_webhook and host_activities_webhook for "No Team".
		fpw := webhookSettings["failing_policies_webhook"]
		haw := webhookSettings["host_activities_webhook"]
		teamSettings = map[string]any{
			jsonFieldName(t, "WebhookSettings"): map[string]any{
				"failing_policies_webhook": fpw,
				"host_activities_webhook":  haw,
			},
		}
		return teamSettings, nil
	}

	// For regular teams, include all settings
	teamSettings = map[string]interface{}{
		jsonFieldName(t, "Features"):           team.Config.Features,
		jsonFieldName(t, "HostExpirySettings"): team.Config.HostExpirySettings,
		jsonFieldName(t, "WebhookSettings"):    webhookSettings,
	}
	integrations, err := cmd.generateIntegrations(filePath, &GlobalOrTeamIntegrations{TeamIntegrations: &team.Config.Integrations})
	if err != nil {
		return nil, err
	}
	teamSettings[jsonFieldName(t, "Integrations")] = integrations
	switch {
	case cmd.exceptions.Secrets:
		cmd.leftOut.Secrets = true
	case cmd.CLI.Bool("insecure"):
		// If --insecure is set, add real secrets.
		secrets := make([]map[string]string, len(team.Secrets))
		for i, spec := range team.Secrets {
			secrets[i] = map[string]string{"secret": spec.Secret}
		}
		teamSettings["secrets"] = secrets
	default:
		teamSettings["secrets"] = []map[string]string{{"secret": cmd.AddComment(filePath, "TODO: Add your enroll secrets here")}}
		cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
			Filename: filePath,
			Key:      "settings.secrets",
		})
	}
	return teamSettings, nil
}

func (cmd *GenerateGitopsCommand) generateControls(teamId *uint, teamName string, teamMdm *fleet.TeamMDM) (map[string]any, error) {
	t := reflect.TypeFor[spec.GitOpsControls]()
	result := map[string]any{}

	// Premium keeps unassigned scripts in unassigned.yml; Free has no fleets, so they go in default.yml.
	if teamId != nil || !cmd.AppConfig.License.IsPremium() {
		scripts, err := cmd.generateScripts(teamId, teamName)
		if err != nil {
			fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error generating scripts: %s\n", err)
			return nil, err
		}
		result[jsonFieldName(t, "Scripts")] = scripts
	}

	macosSettingsT := reflect.TypeFor[fleet.GitOpsMacOSSettings]()
	macosSettings := map[string]any{}
	windowsSettingsT := reflect.TypeFor[fleet.GitOpsWindowsSettings]()
	windowsSettings := map[string]any{}
	linuxSettingsT := reflect.TypeFor[fleet.LinuxSettings]()
	linuxSettings := map[string]any{}

	if cmd.AppConfig.MDM.EnabledAndConfigured ||
		cmd.AppConfig.MDM.WindowsEnabledAndConfigured ||
		cmd.AppConfig.MDM.AndroidEnabledAndConfigured {

		profiles, err := cmd.generateProfiles(teamId, teamName)
		if err != nil {
			fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error generating profiles: %s\n", err)
			return nil, err
		}

		androidSettingsT := reflect.TypeFor[fleet.GitOpsAndroidSettings]()

		if cmd.AppConfig.MDM.EnabledAndConfigured {
			if profiles != nil {
				if appleProfiles, _ := profiles["apple_profiles"].([]map[string]any); len(appleProfiles) > 0 {
					macosSettings[jsonFieldName(macosSettingsT, "CustomSettings")] = appleProfiles
				}
			}
			if cmd.AppConfig.License.IsPremium() {
				assets, err := cmd.generateAssets(teamId, teamName)
				if err != nil {
					fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error generating assets: %s\n", err)
					return nil, err
				}
				if len(assets) > 0 {
					macosSettings[jsonFieldName(macosSettingsT, "Assets")] = assets
				}
			}

		}
		if cmd.AppConfig.MDM.WindowsEnabledAndConfigured {
			if profiles != nil {
				if windowsProfiles, _ := profiles["windows_profiles"].([]map[string]any); len(windowsProfiles) > 0 {
					windowsSettings[jsonFieldName(windowsSettingsT, "CustomSettings")] = windowsProfiles
				}
			}
		}
		if cmd.AppConfig.MDM.AndroidEnabledAndConfigured && profiles != nil {
			if len(profiles["android_profiles"].([]map[string]any)) > 0 {
				result[jsonFieldName(t, "AndroidSettings")] = map[string]any{
					jsonFieldName(androidSettingsT, "CustomSettings"): profiles["android_profiles"],
				}
			}
		}
	}

	// Get any Android certificate templates.
	var certSummaries []*fleet.CertificateTemplateResponseSummary
	var err error
	if teamId == nil {
		certSummaries, err = cmd.Client.GetCertificateTemplates("")
	} else {
		certSummaries, err = cmd.Client.GetCertificateTemplates(strconv.FormatUint(uint64(*teamId), 10))
	}
	if err != nil {
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting certificate templates: %s\n", err)
		return nil, err
	}

	mdmT := reflect.TypeFor[fleet.TeamMDM]()

	if len(certSummaries) > 0 {
		androidSettingsType := reflect.TypeFor[fleet.GitOpsAndroidSettings]()
		certType := reflect.TypeFor[fleet.CertificateTemplateResponse]()
		fullCerts := make([]map[string]any, 0, len(certSummaries))
		for _, certSummary := range certSummaries {
			cert := map[string]any{
				jsonFieldName(certType, "Name"):                     certSummary.Name,
				jsonFieldName(certType, "CertificateAuthorityName"): certSummary.CertificateAuthorityName,
				jsonFieldName(certType, "SubjectName"):              certSummary.SubjectName,
			}
			// Emit subject_alternative_name only when set, so existing GitOps files for templates
			// without SAN do not pick up a spurious empty key.
			if certSummary.SubjectAlternativeName != "" {
				cert[jsonFieldName(certType, "SubjectAlternativeName")] = certSummary.SubjectAlternativeName
			}
			fullCerts = append(fullCerts, cert)
		}
		androidSettings, ok := result[jsonFieldName(mdmT, "AndroidSettings")].(map[string]any)
		if !ok {
			androidSettings = map[string]any{}
		}
		androidSettings[jsonFieldName(androidSettingsType, "Certificates")] = fullCerts
		result[jsonFieldName(mdmT, "AndroidSettings")] = androidSettings
	}

	if cmd.AppConfig.License.IsPremium() {
		if teamMdm != nil {
			result[jsonFieldName(mdmT, "EnableRecoveryLockPassword")] = teamMdm.EnableRecoveryLockPassword
			result[jsonFieldName(mdmT, "HostNameTemplate")] = teamMdm.HostNameTemplate
			result[jsonFieldName(mdmT, "MacOSUpdates")] = teamMdm.MacOSUpdates
			result[jsonFieldName(mdmT, "IOSUpdates")] = teamMdm.IOSUpdates
			result[jsonFieldName(mdmT, "IPadOSUpdates")] = teamMdm.IPadOSUpdates
			result[jsonFieldName(mdmT, "TvOSUpdates")] = teamMdm.TvOSUpdates
			result[jsonFieldName(mdmT, "WindowsUpdates")] = teamMdm.WindowsUpdates

			macosSettings[jsonFieldName(macosSettingsT, "EnableDiskEncryption")] = teamMdm.MacOSSettings.EnableDiskEncryption.Value
			macosSettings[jsonFieldName(macosSettingsT, "EnableEscrowDiskEncryptionKey")] = teamMdm.MacOSSettings.EnableEscrowDiskEncryptionKey.Value
			windowsSettings[jsonFieldName(windowsSettingsT, "EnableDiskEncryption")] = teamMdm.WindowsSettings.EnableDiskEncryption.Value
			windowsSettings[jsonFieldName(windowsSettingsT, "RequireBitLockerPIN")] = teamMdm.WindowsSettings.RequireBitLockerPIN.Value
			linuxSettings[jsonFieldName(linuxSettingsT, "EnableEscrowDiskEncryptionKey")] = teamMdm.LinuxSettings.EnableEscrowDiskEncryptionKey.Value
		}

		if teamId == nil || *teamId == 0 {
			mdmT := reflect.TypeFor[fleet.MDM]()
			result[jsonFieldName(mdmT, "WindowsMigrationEnabled")] = cmd.AppConfig.MDM.WindowsMigrationEnabled
			result[jsonFieldName(mdmT, "MacOSMigration")] = cmd.AppConfig.MDM.MacOSMigration
			result[jsonFieldName(mdmT, "EnableTurnOnWindowsMDMManually")] = cmd.AppConfig.MDM.EnableTurnOnWindowsMDMManually
			if cmd.AppConfig.MDM.WindowsEnabledAndConfigured && len(cmd.AppConfig.MDM.WindowsEntraTenantIDs.Value) > 0 {
				result[jsonFieldName(mdmT, "WindowsEntraTenantIDs")] = cmd.AppConfig.MDM.WindowsEntraTenantIDs.Value
			}
			if cmd.AppConfig.MDM.WindowsEnabledAndConfigured && len(cmd.AppConfig.MDM.WindowsEntraClientIDs.Value) > 0 {
				result[jsonFieldName(mdmT, "WindowsEntraClientIDs")] = cmd.AppConfig.MDM.WindowsEntraClientIDs.Value
			}
			result[jsonFieldName(mdmT, "AppleRequireHardwareAttestation")] = cmd.AppConfig.MDM.AppleRequireHardwareAttestation
			result[jsonFieldName(mdmT, "OnlyAllowAppleBusinessEnrollment")] = cmd.AppConfig.MDM.OnlyAllowAppleBusinessEnrollment
			result[jsonFieldName(mdmT, "OnlyAllowAndroidZeroTouchEnrollment")] = cmd.AppConfig.MDM.OnlyAllowAndroidZeroTouchEnrollment

			// apple_account_provisioning is a global-only MDM setting. The IdP
			// client secret is masked/non-exportable from the API, so emit a TODO
			// for the user to fill in (mirrors the other secret placeholders).
			if aap := cmd.AppConfig.MDM.AppleAccountProvisioning; aap.Configured() {
				aapT := reflect.TypeFor[fleet.AppleAccountProvisioning]()
				controlsFile := "default.yml"
				// This may look odd but ensures we put it in unassigned.yml if that's where
				// we're putting the rest
				if teamId != nil {
					controlsFile = "fleets/" + teamName + ".yml"
				}
				result[jsonFieldName(mdmT, "AppleAccountProvisioning")] = map[string]any{
					jsonFieldName(aapT, "OAuthIdPTokenURL"):     aap.OAuthIdPTokenURL.Value,
					jsonFieldName(aapT, "OAuthIdPClientID"):     aap.OAuthIdPClientID.Value,
					jsonFieldName(aapT, "OAuthIdPClientSecret"): cmd.AddComment(controlsFile, "TODO: Add your IdP client secret here"),
				}
				cmd.Messages.SecretWarnings = append(cmd.Messages.SecretWarnings, SecretWarning{
					Filename: controlsFile,
					Key:      "apple_account_provisioning.oauth_idp_client_secret",
				})
			}

			macosSettings[jsonFieldName(macosSettingsT, "EnableDiskEncryption")] = cmd.AppConfig.MDM.MacOSSettings.EnableDiskEncryption.Value
			macosSettings[jsonFieldName(macosSettingsT, "EnableEscrowDiskEncryptionKey")] = cmd.AppConfig.MDM.MacOSSettings.EnableEscrowDiskEncryptionKey.Value
			windowsSettings[jsonFieldName(windowsSettingsT, "EnableDiskEncryption")] = cmd.AppConfig.MDM.WindowsSettings.EnableDiskEncryption.Value
			windowsSettings[jsonFieldName(windowsSettingsT, "RequireBitLockerPIN")] = cmd.AppConfig.MDM.WindowsSettings.RequireBitLockerPIN.Value
			linuxSettings[jsonFieldName(linuxSettingsT, "EnableEscrowDiskEncryptionKey")] = cmd.AppConfig.MDM.LinuxSettings.EnableEscrowDiskEncryptionKey.Value
		}

		// The Windows managed local account setting lives in setup_experience too, so a server with only Windows MDM
		// still needs the placeholder.
		needsSetupExperience := teamId != nil && teamMdm != nil && teamMdm.MacOSSetup.EnableManagedLocalAccountWindows.Value
		if teamId != nil && cmd.AppConfig.MDM.EnabledAndConfigured {
			// See if the team has macOS bootstrap package configured.
			bootstrapPackage, err := cmd.Client.GetBootstrapPackageMetadata(*teamId, false)
			if err != nil && !strings.Contains(err.Error(), "bootstrap package for this fleet does not exist") {
				fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting bootstrap package metadata: %s\n", err)
				return nil, err
			}
			hasBootstrapPackage := bootstrapPackage != nil

			// See if the team has a macOS setup scripts configured.
			setupScript, err := cmd.Client.GetSetupExperienceScript(*teamId)
			if err != nil {
				fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting setup script: %s\n", err)
				return nil, err
			}
			hasSetupScript := setupScript != nil

			// See if the team has a macOS enrollment profile configured.
			enrollmentProfile, err := cmd.Client.GetAppleMDMEnrollmentProfile(*teamId)
			if err != nil {
				fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting enrollment profile: %s\n", err)
				return nil, err
			}
			hasEnrollmentProfile := enrollmentProfile != nil

			// If the team has any of these configured, we need to generate the setup_experience section.
			needsSetupExperience = needsSetupExperience || hasBootstrapPackage || hasSetupScript || hasEnrollmentProfile ||
				(teamMdm != nil && (teamMdm.MacOSSetup.EnableEndUserAuthentication ||
					teamMdm.MacOSSetup.EnableManagedLocalAccount.Value ||
					(teamMdm.MacOSSetup.EndUserLocalAccountType.Valid && teamMdm.MacOSSetup.EndUserLocalAccountType.Value != "admin")))
		}
		if needsSetupExperience {
			result[jsonFieldName(mdmT, "MacOSSetup")] = "TODO: update with your setup_experience configuration"
			cmd.Messages.Notes = append(cmd.Messages.Notes, Note{
				Filename: teamName,
				Note:     "The setup_experience configuration is not supported by this tool yet.  To configure it, please follow the Fleet documentation at https://fleetdm.com/docs/configuration/yaml-files#setup-experience",
			})
		}

		if len(linuxSettings) > 0 {
			result[jsonFieldName(t, "LinuxSettings")] = linuxSettings
		}
	}

	if teamId == nil || *teamId == 0 {
		mdmT := reflect.TypeFor[fleet.MDM]()
		// Every tier: omitting it means true, so a Free export must carry a false.
		result[jsonFieldName(mdmT, "EnableProfileValidation")] = cmd.AppConfig.MDM.EnableProfileValidation
		if cmd.AppConfig.MDM.WindowsEnabledAndConfigured {
			result[jsonFieldName(mdmT, "WindowsEnabledAndConfigured")] = true
		}
		if cmd.AppConfig.MDM.AndroidEnabledAndConfigured {
			result[jsonFieldName(mdmT, "AndroidEnabledAndConfigured")] = true
		}
	}

	if len(macosSettings) > 0 {
		result[jsonFieldName(t, "MacOSSettings")] = macosSettings
	}
	if len(windowsSettings) > 0 {
		result[jsonFieldName(t, "WindowsSettings")] = windowsSettings
	}

	return result, nil
}

func (cmd *GenerateGitopsCommand) generateProfiles(teamId *uint, teamName string) (map[string]interface{}, error) {
	// Get profiles.
	profiles, err := cmd.Client.ListConfigurationProfiles(teamId)
	if err != nil {
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting profiles: %v\n", err)
		return nil, err
	}
	if len(profiles) == 0 {
		return nil, nil
	}
	appleProfilesSlice := make([]map[string]any, 0)
	windowsProfilesSlice := make([]map[string]any, 0)
	androidProfilesSlice := make([]map[string]any, 0)
	usedFilenames := make(map[string]bool, len(profiles))
	for _, profile := range profiles {
		profileSpec := map[string]any{}
		// Parse any labels.
		if profile.LabelsIncludeAll != nil {
			labels := make([]string, len(profile.LabelsIncludeAll))
			for i, label := range profile.LabelsIncludeAll {
				labels[i] = label.LabelName
			}
			profileSpec["labels_include_all"] = labels
		}
		if profile.LabelsIncludeAny != nil {
			labels := make([]string, len(profile.LabelsIncludeAny))
			for i, label := range profile.LabelsIncludeAny {
				labels[i] = label.LabelName
			}
			profileSpec["labels_include_any"] = labels
		}
		if profile.LabelsExcludeAny != nil {
			labels := make([]string, len(profile.LabelsExcludeAny))
			for i, label := range profile.LabelsExcludeAny {
				labels[i] = label.LabelName
			}
			profileSpec["labels_exclude_any"] = labels
		}

		// Download the profile contents.
		profileContents, err := cmd.Client.GetProfileContents(profile.ProfileUUID)
		if err != nil {
			fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting profile contents: %s\n", err)
			return nil, err
		}
		profileContentsString := string(profileContents)

		generatedFilename := generateProfileFilename(profile, profileContentsString)
		if generatedFilename == "" {
			continue // Error logged inside generateProfileFilename
		}
		generatedFilename = uniqueFilename(generatedFilename, usedFilenames)

		fileName := fmt.Sprintf("profiles/%s", generatedFilename)
		if teamId == nil {
			fileName = fmt.Sprintf("lib/%s", fileName)
		} else {
			fileName = fmt.Sprintf("lib/%s/%s", teamName, fileName)
		}

		cmd.FilesToWrite[fileName] = profileContentsString
		var path string
		if teamId == nil {
			path = fmt.Sprintf("./%s", fileName)
		} else {
			path = fmt.Sprintf("../%s", fileName)
		}

		profileSpec["path"] = path
		if profile.SelfService {
			profileSpec["self_service"] = true
		}
		if profile.Hidden {
			profileSpec["hidden"] = true
		}

		// Always emitted: the file name is a sanitized copy of the name, so
		// omitting it would rename profiles whose name the file can't carry.
		profileSpec["name"] = profile.Name
		if profile.Description != "" {
			profileSpec["description"] = profile.Description
		}

		// Only declarations can carry one, and the list endpoint doesn't return
		// activations, so it takes a second call.
		var activation []byte
		if profile.Platform == "darwin" && strings.HasSuffix(generatedFilename, ".json") {
			activation, err = cmd.Client.GetProfileActivation(profile.ProfileUUID)
			if err != nil {
				fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting profile activation: %s\n", err)
				return nil, err
			}
		}

		// Written as a sibling file so the generated YAML round-trips through gitops.
		if len(activation) > 0 {
			activationFileName := fmt.Sprintf("activations/%s", generatedFilename)
			if teamId == nil {
				activationFileName = fmt.Sprintf("lib/%s", activationFileName)
			} else {
				activationFileName = fmt.Sprintf("lib/%s/%s", teamName, activationFileName)
			}
			cmd.FilesToWrite[activationFileName] = string(activation)
			if teamId == nil {
				profileSpec["activation"] = fmt.Sprintf("./%s", activationFileName)
			} else {
				profileSpec["activation"] = fmt.Sprintf("../%s", activationFileName)
			}
		}

		switch profile.Platform {
		case "darwin":
			appleProfilesSlice = append(appleProfilesSlice, profileSpec)
		case "windows":
			windowsProfilesSlice = append(windowsProfilesSlice, profileSpec)
		case "android":
			androidProfilesSlice = append(androidProfilesSlice, profileSpec)
		default:
			fmt.Fprintf(cmd.CLI.App.ErrWriter, "Warning: unknown profile platform %s for profile %s, skipping\n", profile.Platform, profile.Name)
		}
	}

	return map[string]any{
		"apple_profiles":   appleProfilesSlice,
		"windows_profiles": windowsProfilesSlice,
		"android_profiles": androidProfilesSlice,
	}, nil
}

// generateAssets emits the apple_settings.assets section: it writes each DDM
// asset's JSON to an assets/ file and returns the list of path entries.
func (cmd *GenerateGitopsCommand) generateAssets(teamId *uint, teamName string) ([]map[string]any, error) {
	assets, err := cmd.Client.ListDDMAssets(teamId)
	if err != nil {
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting assets: %v\n", err)
		return nil, err
	}
	if len(assets) == 0 {
		return nil, nil
	}

	assetFileNames := make([]string, len(assets))
	for i, asset := range assets {
		assetFileNames[i] = asset.Name + ".json"
	}
	assetFileNames = singleFileNames(assetFileNames)

	result := make([]map[string]any, 0, len(assets))
	for i, asset := range assets {
		contents, err := cmd.Client.DownloadDDMAsset(asset.AssetUUID)
		if err != nil {
			fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting asset contents: %s\n", err)
			return nil, err
		}

		fileName := "assets/" + assetFileNames[i]
		if teamId == nil {
			fileName = fmt.Sprintf("lib/%s", fileName)
		} else {
			fileName = fmt.Sprintf("lib/%s/%s", teamName, fileName)
		}
		cmd.FilesToWrite[fileName] = string(contents)

		path := fmt.Sprintf("./%s", fileName)
		if teamId != nil {
			path = fmt.Sprintf("../%s", fileName)
		}
		result = append(result, map[string]any{"path": path})
	}

	return result, nil
}

func (cmd *GenerateGitopsCommand) generateScripts(teamId *uint, teamName string) ([]map[string]interface{}, error) {
	// Get scripts.
	query := ""
	if teamId != nil {
		query = fmt.Sprintf("fleet_id=%d", *teamId)
	}
	scripts, err := cmd.Client.ListScripts(query)
	if err != nil {
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting scripts: %s\n", err)
		return nil, err
	}
	if len(scripts) == 0 {
		return nil, nil
	}

	scriptFileNames := make([]string, len(scripts))
	for i, script := range scripts {
		scriptFileNames[i] = script.Name
	}
	scriptFileNames = singleFileNames(scriptFileNames)

	scriptSlice := make([]map[string]interface{}, len(scripts))
	// For each script, get the contents and add a new file for output.
	for i, script := range scripts {
		fileName := "scripts/" + scriptFileNames[i]
		if teamId == nil {
			fileName = fmt.Sprintf("lib/%s", fileName)
		} else {
			fileName = fmt.Sprintf("lib/%s/%s", teamName, fileName)
		}
		scriptContents, err := cmd.Client.GetScriptContents(script.ID)
		if err != nil {
			fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting script contents: %s\n", err)
			return nil, err
		}
		cmd.FilesToWrite[fileName] = string(scriptContents)
		var path string
		if teamId == nil {
			path = fmt.Sprintf("./%s", fileName)
		} else {
			path = fmt.Sprintf("../%s", fileName)
		}
		scriptSlice[i] = map[string]interface{}{
			"path": path,
		}
		cmd.ScriptList[script.ID] = path
	}
	return scriptSlice, nil
}

func (cmd *GenerateGitopsCommand) generatePolicies(teamId *uint, filePath string) ([]map[string]any, error) {
	policies, err := cmd.Client.GetPolicies(teamId)
	if err != nil {
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting policies: %s\n", err)
		return nil, err
	}
	if len(policies) == 0 {
		return nil, nil
	}
	t := reflect.TypeOf(fleet.Policy{})
	result := make([]map[string]interface{}, len(policies))
	for i, policy := range policies {
		automation := func(a fleet.PolicyAutomation) bool {
			return policy.AutomationType != nil && *policy.AutomationType == a
		}
		policySpec := map[string]interface{}{
			jsonFieldName(t, "Name"):                         policy.Name,
			jsonFieldName(t, "Description"):                  policy.Description,
			jsonFieldName(t, "Resolution"):                   policy.Resolution,
			jsonFieldName(t, "Platform"):                     policy.Platform,
			jsonFieldName(t, "CalendarEventsEnabled"):        automation(fleet.PolicyAutomationCalendar),
			jsonFieldName(t, "ConditionalAccessEnabled"):     automation(fleet.PolicyAutomationConditionalAccess),
			jsonFieldName(t, "ContinuousAutomationsEnabled"): policy.ContinuousAutomationsEnabled,
			"webhooks_and_tickets_enabled":                   automation(fleet.PolicyAutomationWebhookOrTicket),
		}
		if cmd.AppConfig.License.IsPremium() {
			policySpec[jsonFieldName(t, "Critical")] = policy.Critical
			policySpec[jsonFieldName(t, "Hidden")] = policy.Hidden
		}

		if policy.Type == fleet.PolicyTypeDynamic {
			policySpec[jsonFieldName(t, "Query")] = policy.Query
		}

		if policy.PatchSoftware != nil {
			cachedSWTitle := cmd.SoftwareList[policy.PatchSoftware.SoftwareTitleID]
			if cachedSWTitle.MaintainedAppID == 0 {
				return nil, fmt.Errorf("The patch policy %q references a software installer that is no longer a Fleet-maintained app. Please delete the policy manually.", policy.Name)
			}

			fma, err := cmd.Client.GetFleetMaintainedApp(cachedSWTitle.MaintainedAppID)
			if err != nil {
				return nil, err
			}
			policySpec["fleet_maintained_app_slug"] = fma.Slug
			policySpec[jsonFieldName(t, "PatchWhenClosed")] = policy.PatchWhenClosed
			policySpec[jsonFieldName(t, "NotifyBeforePatching")] = policy.NotifyBeforePatching
			policySpec[jsonFieldName(t, "PatchDeadline")] = policy.PatchDeadline
			policySpec[jsonFieldName(t, "ForcePatch")] = policy.ForcePatch
		}
		if policy.Type != "" {
			policySpec["type"] = policy.Type
		}

		// Handle software automation.
		if policy.InstallSoftware != nil && policy.Type != fleet.PolicyTypePatch {
			software := cmd.SoftwareList[policy.InstallSoftware.SoftwareTitleID]
			var pkg SoftwarePackage
			if policy.InstallSoftware.SoftwareInstallerID != nil {
				pkg = software.Packages[*policy.InstallSoftware.SoftwareInstallerID]
			}
			switch {
			case software.MaintainedAppID != 0 && software.Slug != "":
				policySpec["install_software"] = map[string]any{
					"fleet_maintained_app_slug": software.Slug,
				}
			case pkg.Hash != "":
				policySpec["install_software"] = map[string]any{
					"hash_sha256": pkg.Hash + " " + pkg.Comment,
				}
			case software.AppStoreId != "":
				policySpec["install_software"] = map[string]any{
					"app_store_id": software.AppStoreId,
				}
			default:
				policySpec["install_software"] = map[string]interface{}{
					"hash_sha256": cmd.AddComment(filePath, "TODO: Add your hash_sha256 here"),
				}
				cmd.Messages.Notes = append(cmd.Messages.Notes, Note{
					Filename: filePath,
					Note:     fmt.Sprintf("Warning: policy %s software (install_software) has no hash_sha256.  This is required for GitOps to work.  Please add the hash_sha256 manually.", policy.Name),
				})
			}
		}
		// Handle script automation.
		if policy.RunScript != nil {
			if scriptPath, ok := cmd.ScriptList[policy.RunScript.ID]; ok {
				policySpec["run_script"] = map[string]interface{}{
					"path": scriptPath,
				}
			}
		}

		// handle profile automation
		if policy.ResendConfigurationProfile != nil {
			policySpec["resend_configuration_profile"] = policy.ResendConfigurationProfile.Name
		}

		// Parse any labels.
		if policy.LabelsIncludeAny != nil && cmd.AppConfig.License.IsPremium() {
			policySpec["labels_include_any"] = fleet.LabelIdentsToNames(policy.LabelsIncludeAny)
		}
		if policy.LabelsIncludeAll != nil && cmd.AppConfig.License.IsPremium() {
			policySpec["labels_include_all"] = fleet.LabelIdentsToNames(policy.LabelsIncludeAll)
		}
		if policy.LabelsExcludeAny != nil && cmd.AppConfig.License.IsPremium() {
			policySpec["labels_exclude_any"] = fleet.LabelIdentsToNames(policy.LabelsExcludeAny)
		}
		if policy.LabelsExcludeAll != nil && cmd.AppConfig.License.IsPremium() {
			policySpec["labels_exclude_all"] = fleet.LabelIdentsToNames(policy.LabelsExcludeAll)
		}
		result[i] = policySpec
	}
	return result, nil
}

// webhookSettingsMap serializes the given webhook settings struct to a map.
func webhookSettingsMap(webhookSettings any) (map[string]any, error) {
	b, err := json.Marshal(webhookSettings)
	if err != nil {
		return nil, fmt.Errorf("marshal webhook settings: %w", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("unmarshal webhook settings: %w", err)
	}
	return m, nil
}

func (cmd *GenerateGitopsCommand) generateQueries(teamId *uint) ([]map[string]interface{}, error) {
	queries, err := cmd.Client.GetQueries(teamId, nil)
	if err != nil {
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting queries: %s\n", err)
		return nil, err
	}
	if len(queries) == 0 {
		return nil, nil
	}
	t := reflect.TypeOf(fleet.Query{})
	result := make([]map[string]interface{}, len(queries))
	for i, query := range queries {
		querySpec := map[string]interface{}{
			jsonFieldName(t, "Name"):               query.Name,
			jsonFieldName(t, "Description"):        query.Description,
			jsonFieldName(t, "Query"):              query.Query,
			jsonFieldName(t, "Platform"):           query.Platform,
			jsonFieldName(t, "Interval"):           query.Interval,
			jsonFieldName(t, "ObserverCanRun"):     query.ObserverCanRun,
			jsonFieldName(t, "AutomationsEnabled"): query.AutomationsEnabled,
			jsonFieldName(t, "MinOsqueryVersion"):  query.MinOsqueryVersion,
			jsonFieldName(t, "Logging"):            query.Logging,
			jsonFieldName(t, "DiscardData"):        query.DiscardData,
		}

		// Parse any labels.
		if query.LabelsIncludeAny != nil {
			querySpec["labels_include_any"] = fleet.LabelIdentsToNames(query.LabelsIncludeAny)
		}
		if query.LabelsIncludeAll != nil && cmd.AppConfig.License.IsPremium() {
			querySpec["labels_include_all"] = fleet.LabelIdentsToNames(query.LabelsIncludeAll)
		}

		result[i] = querySpec
	}
	return result, nil
}

// fmaSlugResolver lazily fetches Fleet-maintained apps for a team via the API
// and builds a map of FMA ID to slug for slug resolution.
type fmaSlugResolver struct {
	client   generateGitopsClient
	teamID   uint
	appsList []fleet.MaintainedApp
	byID     map[uint]string
}

func (r *fmaSlugResolver) resolve(fmaID uint) (string, error) {
	if r.byID == nil {
		if r.appsList == nil {
			var err error
			r.appsList, err = r.client.ListFleetMaintainedApps(r.teamID)
			if err != nil {
				return "", err
			}
		}
		r.byID = make(map[uint]string, len(r.appsList))
		for _, a := range r.appsList {
			r.byID[a.ID] = a.Slug
		}
	}
	return r.byID[fmaID], nil
}

// inHouseAppKey identifies the .ipa an in-house app title came from. An iOS
// .ipa has an iOS and an iPadOS title. A tvOS .ipa is a different archive with
// one title, and it can have the same bundle identifier as the iOS one.
func inHouseAppKey(bundleIdentifier *string, platform string) string {
	if platform == string(fleet.TVOSPlatform) {
		return ptr.ValOrZero(bundleIdentifier) + "\x00" + platform
	}
	return ptr.ValOrZero(bundleIdentifier)
}

// isDuplicateInHouseApp returns true if this in-house app (.ipa) has already
// been seen. An iOS in-house app generates two software titles (one for iOS,
// one for iPadOS) so we deduplicate them.
func isDuplicateInHouseApp(sw fleet.SoftwareTitleListResult, seen map[string]struct{}) bool {
	if len(sw.Packages) == 0 {
		return false
	}
	if filepath.Ext(sw.Packages[0].Name) != ".ipa" {
		return false
	}
	key := inHouseAppKey(sw.BundleIdentifier, sw.Packages[0].Platform)
	if _, ok := seen[key]; ok {
		return true
	}
	seen[key] = struct{}{}
	return false
}

// generateSoftwareForValidation produces a minimal software spec from
// server-side data for GitOps validation (policy install_software and patch
// policy references). It only calls ListSoftwareTitles (not GetSoftwareTitleByID
// per title), skipping scripts, icons, setup experience, labels, etc.
// It also returns SoftwarePackageResponse/VPPAppResponse slices with title IDs
// for policy title ID resolution in doGitOpsPolicies.
func generateSoftwareForValidation(client generateGitopsClient, appConfig *fleet.EnrichedAppConfig, teamID uint) (
	softwareSpec map[string]any,
	installers []fleet.SoftwarePackageResponse,
	vppApps []fleet.VPPAppResponse,
	err error,
) {
	const perPage = 1000
	var titles []fleet.SoftwareTitleListResult
	for page := 0; ; page++ {
		// order_key is load-bearing here, not cosmetic: the default order is by
		// hosts_count, which changes as hosts install and uninstall software. An
		// unstable order across a paginated read can duplicate or skip titles, and it
		// makes every regenerated file differ from the last for no config reason.
		query := fmt.Sprintf("available_for_install=1&fleet_id=%d&per_page=%d&page=%d&order_key=name", teamID, perPage, page)
		pageTitles, err := client.ListSoftwareTitles(query)
		if err != nil {
			return nil, nil, nil, err
		}
		titles = append(titles, pageTitles...)
		if len(pageTitles) < perPage {
			break
		}
	}
	if len(titles) == 0 {
		return nil, nil, nil, nil
	}

	result := make(map[string]any)
	packages := make([]map[string]any, 0)
	appStoreApps := make([]map[string]any, 0)
	fmas := make([]map[string]any, 0)
	dedupeInHouseApps := make(map[string]struct{})
	slugResolver := &fmaSlugResolver{client: client, teamID: teamID}

	for _, sw := range titles {
		if isDuplicateInHouseApp(sw, dedupeInHouseApps) {
			continue
		}

		titleID := sw.ID

		switch {
		case len(sw.Packages) > 0:
			for _, pkg := range sw.Packages {
				spec := make(map[string]any)
				installer := fleet.SoftwarePackageResponse{
					TitleID:     &titleID,
					InstallerID: pkg.InstallerID,
					HashSHA256:  pkg.HashSHA256,
				}
				installer.HydrateIDAlias()
				if pkg.PackageURL != nil {
					installer.URL = *pkg.PackageURL
				}

				if pkg.FleetMaintainedAppID != nil {
					slug, err := slugResolver.resolve(*pkg.FleetMaintainedAppID)
					if err != nil {
						return nil, nil, nil, err
					}
					spec["slug"] = slug
					installer.Slug = slug
					fmas = append(fmas, spec)
				} else {
					// hash_sha256 and url are only valid for packages, not FMAs.
					spec["hash_sha256"] = pkg.HashSHA256
					if pkg.PackageURL != nil {
						spec["url"] = *pkg.PackageURL
					}
					packages = append(packages, spec)
				}
				installers = append(installers, installer)
			}

		case len(sw.AppStoreApps) > 0:
			appStoreApps = append(appStoreApps, map[string]any{
				"app_store_id": sw.AppStoreApps[0].AppStoreID,
				"platform":     sw.AppStoreApps[0].Platform,
			})
			vppApps = append(vppApps, fleet.VPPAppResponse{
				TitleID:    &titleID,
				AppStoreID: sw.AppStoreApps[0].AppStoreID,
				Platform:   sw.AppStoreApps[0].Platform,
			})
		}
	}

	if len(packages) > 0 {
		result["packages"] = packages
	}
	if len(appStoreApps) > 0 {
		result["app_store_apps"] = appStoreApps
	}
	if len(fmas) > 0 {
		result["fleet_maintained_apps"] = fmas
	}

	return result, installers, vppApps, nil
}

// setSetupExperienceKeys writes a package's setup experience selection into its
// spec. A selection that includes a cross-platform target goes entirely into
// setup_experience_platform, the documented way to name more than one platform.
func setSetupExperienceKeys(spec map[string]any, nativeSelected bool, crossTargets []string, nativePlatform string) {
	if len(crossTargets) == 0 {
		if nativeSelected {
			spec["setup_experience"] = true
		}
		return
	}
	platforms := slices.Clone(crossTargets)
	if nativeSelected && nativePlatform != "" {
		platforms = append(platforms, nativePlatform)
	}
	slices.Sort(platforms)
	spec["setup_experience_platform"] = strings.Join(platforms, ",")
}

func (cmd *GenerateGitopsCommand) exceptedNote(exception string) string {
	changeManagementURL := strings.TrimRight(cmd.AppConfig.ServerSettings.ServerURL, "/") + "/settings/integrations/change-management"
	return fmt.Sprintf("%q is excepted from GitOps management and was left out. To include it, disable the exception at %s and run this command again.", exception, changeManagementURL)
}

// leftOutException returns the exception that left key, or a key under it, out
// of fileName, if any. Exceptions apply to every file, but each file holds only
// some keys.
func (cmd *GenerateGitopsCommand) leftOutException(fileName, key string) (string, bool) {
	paths := map[string]string{"labels": "labels", "settings.secrets": "secrets", "software": "software"}
	switch fileName {
	case "default.yml":
		paths = map[string]string{"labels": "labels", "org_settings.secrets": "secrets"}
	case "fleets/" + unassignedFileName + ".yml":
		paths = map[string]string{"software": "software"}
	}
	isLeftOut := map[string]bool{"labels": cmd.leftOut.Labels, "secrets": cmd.leftOut.Secrets, "software": cmd.leftOut.Software}
	for path, exception := range paths {
		if isLeftOut[exception] && (key == path || strings.HasPrefix(key, path+".") || strings.HasPrefix(path, key+".")) {
			return exception, true
		}
	}
	return "", false
}

// addToSoftwareList records how policies reference sw: by hash,
// Fleet-maintained app, or App Store ID.
func (cmd *GenerateGitopsCommand) addToSoftwareList(filePath string, sw fleet.SoftwareTitleListResult, slugResolver *fmaSlugResolver) error {
	switch {
	case len(sw.Packages) > 0:
		swEntry := Software{Packages: make(map[uint]SoftwarePackage)}
		for _, pkg := range sw.Packages {
			pkgName := ""
			if pkg.Name != "" {
				pkgName = fmt.Sprintf(" (%s)", pkg.Name)
			}
			var comment string
			if fleet.IsScriptPackage(strings.ToLower(filepath.Ext(pkg.Name))) {
				comment = cmd.AddComment(filePath, fmt.Sprintf("%s%s", sw.Name, pkgName))
			} else {
				comment = cmd.AddComment(filePath, fmt.Sprintf("%s%s version %s", sw.Name, pkgName, pkg.Version))
			}
			swPackage := SoftwarePackage{
				Hash:    pkg.HashSHA256,
				Comment: comment,
			}
			if pkg.FleetMaintainedAppID != nil {
				swEntry.MaintainedAppID = *pkg.FleetMaintainedAppID
				slug, err := slugResolver.resolve(*pkg.FleetMaintainedAppID)
				if err != nil {
					return err
				}
				swEntry.Slug = slug
			}
			swEntry.Packages[pkg.InstallerID] = swPackage
		}
		cmd.SoftwareList[sw.ID] = swEntry
	case len(sw.AppStoreApps) > 0:
		cmd.SoftwareList[sw.ID] = Software{
			AppStoreId: sw.AppStoreApps[0].AppStoreID,
		}
	}
	return nil
}

// listSoftwareForPolicies fills cmd.SoftwareList without generating the
// software key, for a fleet whose software is excepted from GitOps: its
// policies still reference that software.
func (cmd *GenerateGitopsCommand) listSoftwareForPolicies(filePath string, teamID uint) error {
	software, err := cmd.Client.ListSoftwareTitles(fmt.Sprintf("available_for_install=1&fleet_id=%d&order_key=name", teamID))
	if err != nil {
		return err
	}
	slugResolver := &fmaSlugResolver{client: cmd.Client, teamID: teamID}
	for _, sw := range software {
		if err := cmd.addToSoftwareList(filePath, sw, slugResolver); err != nil {
			return err
		}
	}
	return nil
}

func (cmd *GenerateGitopsCommand) generateSoftware(filePath string, teamID uint, teamFilename string, downloadIcons bool) (map[string]interface{}, error) {
	if !cmd.AppConfig.License.IsPremium() {
		return nil, nil // software is premium-only
	}

	// Sorted by name so regenerating an unchanged config produces an unchanged file.
	// The default order is by hosts_count, so the software list reshuffles whenever a
	// host installs or uninstalls something, which shows up as a diff with no
	// configuration change behind it.
	query := fmt.Sprintf("available_for_install=1&fleet_id=%d&order_key=name", teamID)
	software, err := cmd.Client.ListSoftwareTitles(query)
	if err != nil {
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting software: %s\n", err)
		return nil, err
	}
	if len(software) == 0 {
		return nil, nil
	}

	setupSoftwareBySoftwareTitle := make(map[uint]struct{})
	setupSoftwareByPlatformAndAppID := make(map[string]struct{})
	// Emitted as setup_experience_platform (comma-separated) so a UI-set
	// non-native selection round-trips through generate → apply unchanged.
	crossPlatformSelectionsByTitleID := make(map[uint][]string)

	// Fill in InstallDuringSetup for software, as that information is only available
	// from the setup experience endpoint
	platforms := "macos,windows,linux,ios,ipados,tvos,android"
	setupSoftware, err := cmd.Client.GetSetupExperienceSoftware(platforms, teamID)
	if err != nil {
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting setup software: %s\n", err)
		return nil, err
	}
	// Each .ipa produces one title per platform but is deduplicated to a single
	// YAML entry below, so collect its selections keyed by archive and emit
	// them as setup_experience_platform instead of the setup_experience boolean.
	inHouseSetupPlatformsByApp := make(map[string][]string)
	for _, software := range setupSoftware {
		if len(software.Packages) > 0 && software.Packages[0].InstallDuringSetup != nil && *software.Packages[0].InstallDuringSetup {
			pkg := software.Packages[0]
			if filepath.Ext(pkg.Name) == ".ipa" {
				key := inHouseAppKey(software.BundleIdentifier, pkg.Platform)
				inHouseSetupPlatformsByApp[key] = append(inHouseSetupPlatformsByApp[key], pkg.Platform)
			} else {
				setupSoftwareBySoftwareTitle[software.ID] = struct{}{}
			}
		}
		if len(software.AppStoreApps) > 0 {
			appStoreApp := software.AppStoreApps[0]
			if appStoreApp.InstallDuringSetup != nil && *appStoreApp.InstallDuringSetup {
				setupSoftwareByPlatformAndAppID[fleet.VPPAppID{AdamID: appStoreApp.AppStoreID, Platform: appStoreApp.Platform}.String()] = struct{}{}
			}
		}
	}

	// A title returned by the per-platform setup experience listing whose
	// native platform doesn't match the queried target is a cross-selection.
	for _, crossTarget := range []string{"macos"} {
		crossTitles, err := cmd.Client.GetSetupExperienceSoftware(crossTarget, teamID)
		if err != nil {
			fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting %s setup software: %s\n", crossTarget, err)
			return nil, err
		}
		for _, t := range crossTitles {
			if len(t.Packages) == 0 || t.Packages[0].Platform == "" {
				continue
			}
			pkg := t.Packages[0]
			if pkg.Platform == fleet.CanonicalPlatform(crossTarget) {
				continue
			}
			// The listing returns every title selectable for the target platform,
			// so install_during_setup is what marks a real selection.
			if pkg.InstallDuringSetup == nil || !*pkg.InstallDuringSetup {
				continue
			}
			// Emit the canonical platform token ("darwin", not "macos") to match
			// the query/policy/label `platform` convention.
			crossPlatformSelectionsByTitleID[t.ID] = append(crossPlatformSelectionsByTitleID[t.ID], fleet.CanonicalPlatform(crossTarget))
		}
	}

	result := make(map[string]any)
	packages := make([]map[string]any, 0)
	appStoreApps := make([]map[string]any, 0)
	fmas := make([]map[string]any, 0)
	dedupeInHouseApps := make(map[string]struct{})
	takenFilenamePrefixes := make(map[string]bool)
	slugResolver := &fmaSlugResolver{client: cmd.Client, teamID: teamID}
	for _, sw := range software {
		if isDuplicateInHouseApp(sw, dedupeInHouseApps) {
			continue
		}

		// Detect if this is a script package (.sh or .ps1 file)
		// Script packages have the file contents as the install script internally,
		// but these fields should NOT be exposed in GitOps YAML as they are not
		// user-configurable for script packages.
		isScriptPackage := len(sw.Packages) > 0 &&
			fleet.IsScriptPackage(strings.ToLower(filepath.Ext(sw.Packages[0].Name)))

		softwareSpec := make(map[string]interface{})
		err := cmd.addToSoftwareList(filePath, sw, slugResolver)
		if err != nil {
			return nil, err
		}
		switch {
		case len(sw.Packages) > 0:
			if sw.HashSHA256 == nil {
				cmd.Messages.Notes = append(cmd.Messages.Notes, Note{
					Filename: filePath,
					Note:     fmt.Sprintf("Warning: software %s has no hash_sha256.  This is required for GitOps to work.  Please add it manually.", sw.Name),
				})
				softwareSpec["hash_sha256"] = cmd.AddComment(filePath, "TODO: Add your hash_sha256 here")
			} else {
				onlyPackageComment := cmd.SoftwareList[sw.ID].Packages[sw.Packages[0].InstallerID].Comment
				softwareSpec["hash_sha256"] = *sw.HashSHA256 + " " + onlyPackageComment
			}
		case len(sw.AppStoreApps) > 0:
			softwareSpec["app_store_id"] = sw.AppStoreApps[0].AppStoreID
		default:
			fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error: software %s has no software package or app store app\n", sw.Name)
			continue
		}

		softwareTitle, err := cmd.Client.GetSoftwareTitleByID(sw.ID, &teamID)
		if err != nil {
			fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting software title %s: %s\n", sw.Name, err)
			return nil, err
		}

		// A title with more than one custom package is written to its own package YAML
		// file, referenced by a single path entry in the fleet file.
		if len(softwareTitle.Packages) > 1 {
			_, inSetup := setupSoftwareBySoftwareTitle[softwareTitle.ID]
			crosses := crossPlatformSelectionsByTitleID[softwareTitle.ID]
			entry, err := cmd.generateMultiPackage(softwareTitle, sw.Name, teamID, teamFilename, downloadIcons, inSetup, crosses)
			if err != nil {
				return nil, err
			}
			packages = append(packages, entry)
			continue
		}

		var slug string

		if len(softwareTitle.Packages) > 0 {
			firstPackage := &softwareTitle.Packages[0]
			filenamePrefix := uniqueFilename(generateFilename(sw.Name)+"-"+firstPackage.Platform, takenFilenamePrefixes)
			scriptExtension := scriptExtensionForPlatform(firstPackage.Platform)

			var fmaInstallScriptModified, fmaUninstallScriptModified bool
			if firstPackage.FleetMaintainedAppID != nil {
				slug, err = slugResolver.resolve(*firstPackage.FleetMaintainedAppID)
				if err != nil {
					return nil, err
				}
				fma, err := maintained_apps.Hydrate(context.Background(), &fleet.MaintainedApp{
					ID:   *firstPackage.FleetMaintainedAppID,
					Slug: slug,
				}, "", nil, nil)
				if err != nil {
					return nil, err
				}

				fmaInstallScriptModified = fma.InstallScript != firstPackage.InstallScript
				fmaUninstallScriptModified = fma.UninstallScript != firstPackage.UninstallScript
			}

			shouldWriteScript := func(fmaID *uint, scriptContents string, scriptModified bool) bool {
				if fmaID != nil {
					return scriptModified && scriptContents != ""
				}

				return scriptContents != ""
			}

			// Only output install_script, post_install_script, uninstall_script, and
			// pre_install_query for non-script packages
			if !isScriptPackage {
				if shouldWriteScript(firstPackage.FleetMaintainedAppID, firstPackage.InstallScript, fmaInstallScriptModified) {
					script := firstPackage.InstallScript
					fileName := fmt.Sprintf("lib/%s/scripts/%s", teamFilename, filenamePrefix+"-install"+scriptExtension)
					path := fmt.Sprintf("../%s", fileName)
					softwareSpec["install_script"] = map[string]interface{}{
						"path": path,
					}
					cmd.FilesToWrite[fileName] = script
				}

				if firstPackage.PostInstallScript != "" {
					script := firstPackage.PostInstallScript
					fileName := fmt.Sprintf("lib/%s/scripts/%s", teamFilename, filenamePrefix+"-postinstall"+scriptExtension)
					path := fmt.Sprintf("../%s", fileName)
					softwareSpec["post_install_script"] = map[string]interface{}{
						"path": path,
					}
					cmd.FilesToWrite[fileName] = script
				}

				if shouldWriteScript(firstPackage.FleetMaintainedAppID, firstPackage.UninstallScript, fmaUninstallScriptModified) {
					script := firstPackage.UninstallScript
					fileName := fmt.Sprintf("lib/%s/scripts/%s", teamFilename, filenamePrefix+"-uninstall"+scriptExtension)
					path := fmt.Sprintf("../%s", fileName)
					softwareSpec["uninstall_script"] = map[string]interface{}{
						"path": path,
					}
					cmd.FilesToWrite[fileName] = script
				}

				// With patch_when_closed, notify_before_patching, or patch_deadline on, this holds Fleet's
				// managed app open query, which gitops rejects.
				patchPolicy := firstPackage.PatchPolicy
				if firstPackage.PreInstallQuery != "" &&
					(patchPolicy == nil || (!patchPolicy.PatchWhenClosed && !patchPolicy.NotifyBeforePatching && !patchPolicy.PatchDeadline)) {
					query := firstPackage.PreInstallQuery
					fileName := fmt.Sprintf("lib/%s/queries/%s", teamFilename, filenamePrefix+"-preinstallquery.yml")
					path := fmt.Sprintf("../%s", fileName)
					softwareSpec["pre_install_query"] = map[string]interface{}{
						"path": path,
					}
					cmd.FilesToWrite[fileName] = []map[string]interface{}{{
						"query": query,
					}}
				}
			}

			if firstPackage.SelfService {
				softwareSpec["self_service"] = firstPackage.SelfService
			}

			if firstPackage.URL != "" {
				softwareSpec["url"] = firstPackage.URL
			}

			if firstPackage.Categories != nil {
				softwareSpec["categories"] = firstPackage.Categories
			}

			if softwareTitle.DisplayName != "" {
				softwareSpec["display_name"] = softwareTitle.DisplayName
			}

			// each package is listed once in software, so we can pull icon directly here
			if downloadIcons && softwareTitle.IconUrl != nil && strings.HasPrefix(*softwareTitle.IconUrl, "/api") {
				fileName := fmt.Sprintf("lib/%s/icons/%s", teamFilename, filenamePrefix+"-icon.png")
				path := fmt.Sprintf("../%s", fileName)
				softwareSpec["icon"] = map[string]interface{}{
					"path": path,
				}
				icon, err := cmd.Client.GetSoftwareTitleIcon(softwareTitle.ID, teamID)
				if err != nil {
					fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting software icon %s: %s\n", sw.Name, err)
					return nil, err
				}

				// TODO write files immediately rather than queueing them up
				cmd.FilesToWrite[fileName] = icon
			}

			// Emit managed app configuration for iOS / iPadOS in-house apps. The
			// API returns it as a JSON-encoded string of XML; unwrap and write
			// the raw XML alongside the package's other artifacts.
			if len(firstPackage.Configuration) > 0 {
				var xmlStr string
				if err := json.Unmarshal(firstPackage.Configuration, &xmlStr); err != nil {
					fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error decoding in-house app configuration %s: %s\n", sw.Name, err)
					return nil, err
				}
				if xmlStr != "" {
					fileName := fmt.Sprintf("lib/%s/software/%s", teamFilename, filenamePrefix+"-config.xml")
					softwareSpec["configuration"] = map[string]any{
						"path": fmt.Sprintf("../%s", fileName),
					}
					cmd.FilesToWrite[fileName] = []byte(xmlStr)
				}
			}
		}

		if len(softwareTitle.AppStoreApps) > 0 {
			firstAppStoreApp := softwareTitle.AppStoreApps[0]
			filenamePrefix := uniqueFilename(generateFilename(sw.Name)+"-"+string(firstAppStoreApp.Platform), takenFilenamePrefixes)
			softwareSpec["platform"] = firstAppStoreApp.Platform

			if tok := firstAppStoreApp.VPPToken; tok != nil && firstAppStoreApp.Platform != fleet.AndroidPlatform {
				tokenCount, err := cmd.vppTokenCount(teamID)
				if err != nil {
					return nil, err
				}
				if tokenCount > 1 {
					softwareSpec["location"] = tok.Location
				}
			}

			if softwareTitle.DisplayName != "" {
				softwareSpec["display_name"] = softwareTitle.DisplayName
			}

			if downloadIcons && softwareTitle.IconUrl != nil && strings.HasPrefix(*softwareTitle.IconUrl, "/api") {
				fileName := fmt.Sprintf("lib/%s/icons/%s", teamFilename, filenamePrefix+"-icon.png")
				path := fmt.Sprintf("../%s", fileName)
				softwareSpec["icon"] = map[string]any{
					"path": path,
				}
				icon, err := cmd.Client.GetSoftwareTitleIcon(softwareTitle.ID, teamID)
				if err != nil {
					fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting software icon %s: %s\n", sw.Name, err)
					return nil, err
				}

				// TODO write files immediately rather than queueing them up
				cmd.FilesToWrite[fileName] = icon
			}

			appVersions := softwareTitle.AppStoreApps
			var versionSpecs []map[string]any
			if len(appVersions) > 1 || firstAppStoreApp.VersionName != fleet.DefaultAppStoreAppVersionName {
				versionSpecs = make([]map[string]any, 0, len(appVersions))
			}

			usedVersionFilenamePrefixes := make(map[string]struct{}, len(appVersions))
			for _, version := range appVersions {
				versionSpec := softwareSpec
				versionFilenamePrefix := filenamePrefix
				if versionSpecs != nil {
					versionSpec = map[string]any{"name": version.VersionName}
					versionFilenamePrefix = filenamePrefix + "-" + generateFilename(version.VersionName)
					// Add the version id when two version names map to the same file name. Repeat,
					// since the suffixed name can match another version's name.
					for _, ok := usedVersionFilenamePrefixes[versionFilenamePrefix]; ok; _, ok = usedVersionFilenamePrefixes[versionFilenamePrefix] {
						versionFilenamePrefix += fmt.Sprintf("-%d", version.VPPAppsTeamsID)
					}
					usedVersionFilenamePrefixes[versionFilenamePrefix] = struct{}{}
					versionFilenamePrefix = uniqueFilename(versionFilenamePrefix, takenFilenamePrefixes)
				}

				if version.SelfService {
					versionSpec["self_service"] = version.SelfService
				}

				if version.Categories != nil {
					versionSpec["categories"] = version.Categories
				}

				versionLabelKey, versionLabelNames := scopeLabels(version.LabelsIncludeAny, version.LabelsExcludeAny, version.LabelsIncludeAll)
				if versionLabelKey != "" {
					versionSpec[versionLabelKey] = versionLabelNames
				}

				config := version.Configuration
				if config != nil && !slices.Equal(config, json.RawMessage("{}")) {
					// all per-team software-related artifacts are generated in lib/{team}/software
					switch version.Platform {
					case fleet.IOSPlatform, fleet.IPadOSPlatform, fleet.TVOSPlatform:
						// iOS/iPadOS/tvOS configuration is returned as a JSON-encoded
						// string of XML; unwrap and write the raw XML.
						var xmlStr string
						if err := json.Unmarshal(config, &xmlStr); err != nil {
							fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error decoding apple app configuration %s: %s\n", sw.Name, err)
							return nil, err
						}
						if xmlStr == "" {
							break
						}
						fileName := fmt.Sprintf("lib/%s/software/%s", teamFilename, versionFilenamePrefix+"-config.xml")
						versionSpec["configuration"] = map[string]any{
							"path": fmt.Sprintf("../%s", fileName),
						}
						cmd.FilesToWrite[fileName] = []byte(xmlStr)
					default:
						fileName := fmt.Sprintf("lib/%s/software/%s", teamFilename, versionFilenamePrefix+"-config.json")
						versionSpec["configuration"] = map[string]any{
							"path": fmt.Sprintf("../%s", fileName),
						}

						// format config because it is received with incorrect indentation
						var buf bytes.Buffer
						if err := json.Indent(&buf, config, "", "  "); err != nil {
							fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error formatting android app configuration %s: %s\n", sw.Name, err)
							return nil, err
						}

						cmd.FilesToWrite[fileName] = buf.Bytes()
					}
				}

				// export auto-update schedule settings for iOS/iPadOS VPP apps when present.
				// only VPP apps (those with an AdamID) support auto-update schedules.
				if version.AutoUpdateEnabled != nil || version.AutoUpdateStartTime != nil || version.AutoUpdateEndTime != nil {
					if fleet.IsAppleMDMOnlyPlatform(string(version.Platform)) && version.AdamID != "" {
						if version.AutoUpdateEnabled != nil {
							versionSpec["auto_update_enabled"] = *version.AutoUpdateEnabled
						}
						if version.AutoUpdateStartTime != nil {
							versionSpec["auto_update_window_start"] = *version.AutoUpdateStartTime
						}
						if version.AutoUpdateEndTime != nil {
							versionSpec["auto_update_window_end"] = *version.AutoUpdateEndTime
						}
					}
				}

				if version.Platform == fleet.WindowsPlatform {
					// App Store entries live in the fleet file, so paths take the ../lib/<fleet>/ form.
					// Default scripts are left out so re-apply fills the same default.
					// The store ID keeps names apart from a same-named package or Store title.
					scriptPrefix := filenamePrefix + "-" + strings.ToLower(version.AdamID) + strings.TrimPrefix(versionFilenamePrefix, filenamePrefix)
					for _, s := range []struct {
						key, suffix, def string
						contents         *string
					}{
						{"install_script", "-install", msstore.DefaultInstallScript, version.InstallScript},
						{"uninstall_script", "-uninstall", msstore.DefaultUninstallScript, version.UninstallScript},
						{"post_install_script", "-postinstall", "", version.PostInstallScript},
					} {
						if s.contents == nil || *s.contents == "" || *s.contents == s.def {
							continue
						}
						fileName := fmt.Sprintf("lib/%s/scripts/%s", teamFilename, scriptPrefix+s.suffix+".ps1")
						versionSpec[s.key] = map[string]any{"path": "../" + fileName}
						cmd.FilesToWrite[fileName] = *s.contents
					}
					if version.PreInstallQuery != nil && *version.PreInstallQuery != "" {
						fileName := fmt.Sprintf("lib/%s/queries/%s", teamFilename, scriptPrefix+"-preinstallquery.yml")
						versionSpec["pre_install_query"] = map[string]any{"path": "../" + fileName}
						cmd.FilesToWrite[fileName] = []map[string]any{{"query": *version.PreInstallQuery}}
					}
				}

				if versionSpecs != nil {
					versionSpecs = append(versionSpecs, versionSpec)
				}
			}
			if versionSpecs != nil {
				softwareSpec["versions"] = versionSpecs
			}
		}

		var labelKey string
		var labelNames []string
		if len(softwareTitle.Packages) > 0 {
			sp := softwareTitle.Packages[0]
			labelKey, labelNames = scopeLabels(sp.LabelsIncludeAny, sp.LabelsExcludeAny, sp.LabelsIncludeAll)
			_, nativeSelected := setupSoftwareBySoftwareTitle[softwareTitle.ID]
			setSetupExperienceKeys(softwareSpec, nativeSelected, crossPlatformSelectionsByTitleID[softwareTitle.ID], sp.Platform)
			// Never set together with the cross-selection emission above: .ipa
			// titles can't be cross-selected because the setup experience listing
			// excludes them for any non-mobile target platform.
			inHousePlatforms, ok := inHouseSetupPlatformsByApp[inHouseAppKey(softwareTitle.BundleIdentifier, sp.Platform)]
			if ok && filepath.Ext(sp.Name) == ".ipa" && len(inHousePlatforms) > 0 {
				slices.Sort(inHousePlatforms)
				softwareSpec["setup_experience_platform"] = strings.Join(inHousePlatforms, ",")
			}
		} else {
			app := softwareTitle.AppStoreApps[0]
			if _, exists := setupSoftwareByPlatformAndAppID[app.VPPAppID.String()]; exists {
				softwareSpec["setup_experience"] = true
			}
		}
		if labelKey != "" {
			softwareSpec[labelKey] = labelNames
		}

		switch {
		case len(sw.Packages) > 0 && sw.Packages[0].FleetMaintainedAppID != nil:
			fmas = append(fmas, softwareSpec)
			delete(softwareSpec, "hash_sha256")
			delete(softwareSpec, "url")
			softwareSpec["slug"] = slug
			if pv := softwareTitle.Packages[0].PinnedVersion; pv != nil && *pv != "" {
				softwareSpec["version"] = *pv
			}
		case len(sw.Packages) > 0:
			packages = append(packages, softwareSpec)
		case len(sw.AppStoreApps) > 0:
			appStoreApps = append(appStoreApps, softwareSpec)
		}
	}
	if len(packages) > 0 {
		result["packages"] = packages
	}
	if len(appStoreApps) > 0 {
		result["app_store_apps"] = appStoreApps
	}
	if len(fmas) > 0 {
		result["fleet_maintained_apps"] = fmas
	}

	return result, nil
}

func (cmd *GenerateGitopsCommand) generateMultiPackage(title *fleet.SoftwareTitle, swName string, teamID uint, teamFilename string, downloadIcons bool, inSetup bool, crossTargets []string) (map[string]any, error) {
	// Paths inside the package YAML file are resolved relative to that file, which
	// lives in lib/<team>/software, so a sibling dir is reached with ../<dir>/<name>.
	writeSideFile := func(dir string, name string, contents any) string {
		cmd.FilesToWrite[fmt.Sprintf("lib/%s/%s/%s", teamFilename, dir, name)] = contents
		return fmt.Sprintf("../%s/%s", dir, name)
	}

	items := make([]map[string]any, 0, len(title.Packages))
	for i, pkg := range title.Packages {
		prefix := fmt.Sprintf("%s-%s-%d", generateFilename(swName), pkg.Platform, i+1)
		scriptExtension := scriptExtensionForPlatform(pkg.Platform)
		item := map[string]any{"hash_sha256": pkg.StorageID}
		if pkg.URL != "" {
			item["url"] = pkg.URL
		}
		if pkg.SelfService {
			item["self_service"] = true
		}
		if len(pkg.Categories) > 0 {
			item["categories"] = pkg.Categories
		}
		if pkg.InstallScript != "" {
			item["install_script"] = map[string]any{"path": writeSideFile("scripts", prefix+"-install"+scriptExtension, pkg.InstallScript)}
		}
		if pkg.PostInstallScript != "" {
			item["post_install_script"] = map[string]any{"path": writeSideFile("scripts", prefix+"-postinstall"+scriptExtension, pkg.PostInstallScript)}
		}
		if pkg.UninstallScript != "" {
			item["uninstall_script"] = map[string]any{"path": writeSideFile("scripts", prefix+"-uninstall"+scriptExtension, pkg.UninstallScript)}
		}
		if pkg.PreInstallQuery != "" {
			item["pre_install_query"] = map[string]any{"path": writeSideFile("queries", prefix+"-preinstallquery.yml", []map[string]any{{"query": pkg.PreInstallQuery}})}
		}
		if key, names := scopeLabels(pkg.LabelsIncludeAny, pkg.LabelsExcludeAny, pkg.LabelsIncludeAll); key != "" {
			item[key] = names
		}
		items = append(items, item)
	}

	// The icon is per-title, so emit it once on the first package.
	if downloadIcons && title.IconUrl != nil && strings.HasPrefix(*title.IconUrl, "/api") && len(items) > 0 {
		icon, err := cmd.Client.GetSoftwareTitleIcon(title.ID, teamID)
		if err != nil {
			return nil, err
		}
		items[0]["icon"] = map[string]any{"path": writeSideFile("icons", generateFilename(swName)+"-icon.png", icon)}
	}

	// The fleet-level entry points at the package file relative to the fleet file.
	packageFile := fmt.Sprintf("lib/%s/software/%s.package.yml", teamFilename, generateFilename(swName))
	cmd.FilesToWrite[packageFile] = items
	entry := map[string]any{"path": "../" + packageFile}
	// The fleet-level entry is inherited by every package in the file, so a
	// title whose packages differ in their setup experience selection can only
	// round-trip the first-added one.
	var nativePlatform string
	if len(title.Packages) > 0 {
		nativePlatform = title.Packages[0].Platform
	}
	setSetupExperienceKeys(entry, inSetup, crossTargets, nativePlatform)
	if title.DisplayName != "" {
		entry["display_name"] = title.DisplayName
	}
	return entry, nil
}

func scopeLabels(includeAny []fleet.SoftwareScopeLabel, excludeAny []fleet.SoftwareScopeLabel, includeAll []fleet.SoftwareScopeLabel) (string, []string) {
	var labels []fleet.SoftwareScopeLabel
	var key string
	switch {
	case len(includeAny) > 0:
		labels, key = includeAny, "labels_include_any"
	case len(excludeAny) > 0:
		labels, key = excludeAny, "labels_exclude_any"
	case len(includeAll) > 0:
		labels, key = includeAll, "labels_include_all"
	default:
		return "", nil
	}
	names := make([]string, len(labels))
	for i, l := range labels {
		names[i] = l.LabelName
	}
	return key, names
}

func (cmd *GenerateGitopsCommand) generateLabels(team *fleet.Team) ([]map[string]any, error) {
	var tmID uint // default to 0 for pulling global-only labels
	if team != nil {
		tmID = team.ID
	}

	labels, err := cmd.Client.GetLabels(tmID)
	if err != nil {
		fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting labels: %s\n", err)
		return nil, err
	}
	if len(labels) == 0 {
		return nil, nil
	}
	t := reflect.TypeOf(fleet.LabelSpec{})
	result := make([]map[string]interface{}, 0)
	for _, label := range labels {
		if label.LabelType != fleet.LabelTypeRegular {
			continue
		}
		labelSpec := map[string]interface{}{
			jsonFieldName(t, "Name"):                label.Name,
			jsonFieldName(t, "Description"):         label.Description,
			jsonFieldName(t, "LabelMembershipType"): label.LabelMembershipType,
		}
		if label.LabelMembershipType == fleet.LabelMembershipTypeDynamic && label.Platform != "" {
			labelSpec[jsonFieldName(t, "Platform")] = label.Platform
		}
		switch label.LabelMembershipType {
		case fleet.LabelMembershipTypeManual:
			labelSpec[jsonFieldName(t, "Hosts")] = label.Hosts
		case fleet.LabelMembershipTypeDynamic:
			labelSpec[jsonFieldName(t, "Query")] = label.Query
		case fleet.LabelMembershipTypeHostVitals:
			labelSpec[jsonFieldName(t, "HostVitalsCriteria")] = label.HostVitalsCriteria
		}

		result = append(result, labelSpec)
	}
	return result, nil
}

// generateCustomHostVitals emits the existing custom host vital definitions
// (names only; per-host values are never part of GitOps) so a round-trip
// (apply -> generate -> re-apply) is a no-op. Global-only, like the
// `custom_host_vitals:` GitOps key itself.
func (cmd *GenerateGitopsCommand) generateCustomHostVitals() ([]map[string]any, error) {
	const perPage = 1000
	var vitals []fleet.CustomHostVital
	for page := 0; ; page++ {
		query := fmt.Sprintf("per_page=%d&page=%d", perPage, page)
		pageVitals, err := cmd.Client.ListCustomHostVitals(query)
		if err != nil {
			fmt.Fprintf(cmd.CLI.App.ErrWriter, "Error getting custom host vitals: %s\n", err)
			return nil, err
		}
		vitals = append(vitals, pageVitals...)
		if len(pageVitals) < perPage {
			break
		}
	}
	t := reflect.TypeFor[spec.GitOpsCustomHostVital]()
	result := make([]map[string]any, 0, len(vitals))
	for _, vital := range vitals {
		result = append(result, map[string]any{
			jsonFieldName(t, "Name"): vital.Name,
		})
	}
	return result, nil
}

// Matches an escaped backslash too, so that the second half of `\\U0001F44D` isn't taken for an escape.
var uniEscape = regexp.MustCompile(`\\(?:\\|U([0-9A-F]{8}))`)

// unescapeUnicodeU8 restores characters, such as emoji, that the YAML marshaler wrote as \UXXXXXXXX.
// The marshaler only does that above U+FFFF, so anything lower is the user's own text.
func unescapeUnicodeU8(b []byte) []byte {
	return uniEscape.ReplaceAllFunc(b, func(m []byte) []byte {
		if len(m) == 2 { // escaped backslash
			return m
		}
		v, err := strconv.ParseUint(string(m[2:]), 16, 32)
		if err != nil || v <= math.MaxUint16 || v > unicode.MaxRune {
			return m
		}
		return []byte(string(rune(v)))
	})
}

var _ generateGitopsClient = (*service.Client)(nil)
