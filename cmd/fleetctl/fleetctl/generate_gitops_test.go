// filepath: cmd/fleetctl/generate_gitops_test.go
package fleetctl

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/client"
	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/msstore"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/service"
	"github.com/ghodss/yaml"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v2"

	ma "github.com/fleetdm/fleet/v4/ee/maintained-apps"
)

type MockClient struct {
	IsFree           bool
	TeamNameOverride string
	WithoutMDM       bool
	WithoutVPP       bool
	WithAssets       bool
	WithActivations  bool
	// counts GetPatchDeadlineSettings calls
	PatchDeadlineCalls int
	// adds two Windows profiles whose names sanitize to the same file name
	WithCollidingProfileNames bool
	// adds team policies that install different packages of the same software title
	WithMultiPackagePolicies bool
	// override the stored EULA file names, which come from the uploader
	EULAName        string
	WindowsEULAName string
	// no EULA uploaded on either platform
	WithoutEULAs bool
	Exceptions   fleet.GitOpsExceptions
	// replace fleet 1's script with scripts of these names, and override its asset name
	ScriptNames []string
	AssetName   string
	// override the platform of software title 1's package
	PackagePlatform string
}

func (c MockClient) GetProfileActivation(profileID string) ([]byte, error) {
	if !c.WithActivations || profileID != "team-declaration-profile-uuid" {
		return nil, nil
	}
	return []byte(`{"Type":"com.apple.activation.simple","Identifier":"com.example.team-declaration.activation","Payload":{"StandardConfigurations":["com.example.team-declaration"]}}`), nil
}

func (c *MockClient) GetAppConfig() (*fleet.EnrichedAppConfig, error) {
	b, err := os.ReadFile("./testdata/generateGitops/appConfig.json")
	if err != nil {
		return nil, err
	}
	var appConfig fleet.EnrichedAppConfig
	if err := json.Unmarshal(b, &appConfig); err != nil {
		return nil, err
	}
	if c.IsFree == true {
		appConfig.License.Tier = fleet.TierFree
	}
	appConfig.GitOpsConfig.Exceptions = c.Exceptions

	if c.WithoutMDM {
		appConfig.MDM.EnabledAndConfigured = false
		appConfig.MDM.AndroidEnabledAndConfigured = false
		appConfig.MDM.WindowsEnabledAndConfigured = false
	}

	return &appConfig, nil
}

func (MockClient) GetEnrollSecretSpec() (*fleet.EnrollSecretSpec, error) {
	spec := &fleet.EnrollSecretSpec{
		Secrets: []*fleet.EnrollSecret{
			{
				Secret: "some-secret-number-one",
			},
			{
				Secret: "some-secret-number-two",
			},
		},
	}
	return spec, nil
}

func (c *MockClient) ListTeams(query string) ([]fleet.Team, error) {
	var config fleet.TeamConfig
	b, err := os.ReadFile("./testdata/generateGitops/teamConfig.json")
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &config); err != nil {
		return nil, err
	}
	teams := []fleet.Team{
		{
			ID:     1,
			Name:   "Team A 👍",
			Config: config,
			Secrets: []*fleet.EnrollSecret{
				{
					Secret: "some-team-secret",
				},
			},
		},
	}
	if c.TeamNameOverride != "" {
		teams[0].Name = c.TeamNameOverride
	}
	return teams, nil
}

func (c MockClient) ListScripts(query string) ([]*fleet.Script, error) {
	switch query {
	case "":
		return []*fleet.Script{{
			ID:              4,
			Name:            "Script A.sh",
			ScriptContentID: 4,
		}}, nil
	case "fleet_id=1":
		if len(c.ScriptNames) > 0 {
			scripts := make([]*fleet.Script, 0, len(c.ScriptNames))
			for i, name := range c.ScriptNames {
				scripts = append(scripts, &fleet.Script{ID: uint(100 + i), TeamID: new(uint(1)), Name: name})
			}
			return scripts, nil
		}
		return []*fleet.Script{{
			ID:              2,
			TeamID:          ptr.Uint(1),
			Name:            "Script B.ps1",
			ScriptContentID: 2,
		}}, nil
	case "fleet_id=0":
		return []*fleet.Script{{
			ID:              3,
			TeamID:          ptr.Uint(0),
			Name:            "Script Z.ps1",
			ScriptContentID: 3,
		}}, nil
	case "fleet_id=2", "fleet_id=3", "fleet_id=4", "fleet_id=5":
		return nil, nil
	case "fleet_id=6":
		return nil, nil
	default:
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
}

func (c MockClient) ListConfigurationProfiles(teamID *uint) ([]*fleet.MDMConfigProfilePayload, error) {
	if c.WithoutMDM {
		return nil, errors.New("should not have pulled configuration profiles endpoint")
	}

	if teamID == nil {
		return []*fleet.MDMConfigProfilePayload{
			{
				ProfileUUID: "global-macos-mobileconfig-profile-uuid",
				Name:        "Global MacOS MobileConfig Profile",
				Platform:    "darwin",
				Identifier:  "com.example.global-macos-mobileconfig-profile",
				SelfService: true,
				LabelsIncludeAll: []fleet.ConfigurationProfileLabel{{
					LabelName: "Label A",
				}, {
					LabelName: "Label B",
				}},
			},
			{
				ProfileUUID: "global-macos-json-profile-uuid",
				Name:        "Global MacOS JSON Profile",
				Platform:    "darwin",
				Identifier:  "com.example.global-macos-json-profile",
				LabelsExcludeAny: []fleet.ConfigurationProfileLabel{{
					LabelName: "Label C",
				}},
			},
			{
				ProfileUUID: "global-windows-profile-uuid",
				Name:        "Global Windows Profile",
				Description: "Blocks inbound connections",
				Platform:    "windows",
				Hidden:      true,
				LabelsIncludeAny: []fleet.ConfigurationProfileLabel{{
					LabelName: "Label D",
				}},
			},
			{
				ProfileUUID: "global-android-profile-uuid",
				Name:        "Global Android Profile",
				Platform:    "android",
			},
		}, nil
	}
	if *teamID == 1 {
		profiles := []*fleet.MDMConfigProfilePayload{
			{
				ProfileUUID: "test-mobileconfig-profile-uuid",
				Name:        "Team MacOS MobileConfig Profile",
				Platform:    "darwin",
				Identifier:  "com.example.team-macos-mobileconfig-profile",
			},
		}
		if c.WithActivations {
			profiles = append(profiles, &fleet.MDMConfigProfilePayload{
				ProfileUUID: "team-declaration-profile-uuid",
				Name:        "Team Declaration",
				Platform:    "darwin",
				Identifier:  "com.example.team-declaration",
			})
		}
		if c.WithCollidingProfileNames {
			profiles = append(
				profiles,
				&fleet.MDMConfigProfilePayload{ProfileUUID: "team-win-uuid", Name: "Team Win", Platform: "windows"},
				&fleet.MDMConfigProfilePayload{ProfileUUID: "team-dash-win-uuid", Name: "Team-Win", Platform: "windows"},
			)
		}
		return profiles, nil
	}
	if *teamID == 0 || *teamID == 2 || *teamID == 3 || *teamID == 4 || *teamID == 5 || *teamID == 6 {
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected team ID: %v", *teamID)
}

func (c MockClient) ListDDMAssets(teamID *uint) ([]*fleet.DDMAsset, error) {
	if c.IsFree {
		return nil, fleet.ErrMissingLicense
	}
	if !c.WithAssets {
		return nil, nil
	}
	if teamID == nil {
		return []*fleet.DDMAsset{{AssetUUID: "global-asset-uuid", Name: "Global Asset", Identifier: "com.example.global-asset"}}, nil
	}
	if *teamID == 1 {
		return []*fleet.DDMAsset{{AssetUUID: "team-asset-uuid", Name: cmp.Or(c.AssetName, "Team Asset"), Identifier: "com.example.team-asset"}}, nil
	}
	return nil, nil
}

func (MockClient) DownloadDDMAsset(assetUUID string) ([]byte, error) {
	switch assetUUID {
	case "global-asset-uuid":
		return []byte(`{"Type":"com.apple.asset.data","Identifier":"com.example.global-asset","Payload":{"Reference":{"DataURL":"https://example.com/global"}}}`), nil
	case "team-asset-uuid":
		return []byte(`{"Type":"com.apple.asset.data","Identifier":"com.example.team-asset","Payload":{"Reference":{"DataURL":"https://example.com/team"}}}`), nil
	}
	return nil, errors.New("asset not found")
}

func (MockClient) GetScriptContents(scriptID uint) ([]byte, error) {
	if scriptID >= 100 {
		return fmt.Appendf(nil, "script %d", scriptID), nil
	}
	if scriptID == 2 {
		return []byte("pop goes the weasel!"), nil
	}
	if scriptID == 3 {
		return []byte("#!/usr/bin/env pwsh\necho \"Hello from Script B!\""), nil
	}
	if scriptID == 4 {
		return []byte("#!/bin/sh\necho \"Hello from Script A!\""), nil
	}
	return nil, errors.New("script not found")
}

func (MockClient) GetProfileContents(profileID string) ([]byte, error) {
	switch profileID {
	case "global-macos-mobileconfig-profile-uuid":
		return []byte("<xml>global macos mobileconfig profile</xml>"), nil
	case "global-macos-json-profile-uuid":
		return []byte(`{"profile": "global macos json profile"}`), nil
	case "global-windows-profile-uuid":
		return []byte("<xml>global windows profile</xml>"), nil
	case "global-android-profile-uuid":
		return []byte(`{"name": "Global Android Profile", "cameraDisabled": true}`), nil
	case "test-mobileconfig-profile-uuid":
		return []byte("<xml>test mobileconfig profile</xml>"), nil
	case "team-declaration-profile-uuid":
		return []byte(`{"Type":"com.apple.configuration.passcode.settings","Identifier":"com.example.team-declaration","Payload":{}}`), nil
	case "team-win-uuid":
		return []byte("<xml>team win</xml>"), nil
	case "team-dash-win-uuid":
		return []byte("<xml>team-win</xml>"), nil
	}
	return nil, errors.New("profile not found")
}

func (MockClient) GetTeam(teamID uint) (*fleet.Team, error) {
	if teamID == 0 {
		// Return "No Team" configuration with webhook settings
		return &fleet.Team{
			ID:   0,
			Name: "No team",
			Config: fleet.TeamConfig{
				WebhookSettings: fleet.TeamWebhookSettings{
					FailingPoliciesWebhook: fleet.FailingPoliciesWebhookSettings{
						Enable:         true,
						DestinationURL: "https://example.com/no-team-webhook",
						HostBatchSize:  100,
					},
					HostActivitiesWebhook: &fleet.HostActivitiesWebhookSettings{
						Enable:         true,
						DestinationURL: "https://example.com/no-team-activities-webhook",
					},
				},
			},
		}, nil
	}
	if teamID == 1 {
		b, err := os.ReadFile("./testdata/generateGitops/teamConfig.json")
		if err != nil {
			return nil, err
		}
		var config fleet.TeamConfig
		if err := json.Unmarshal(b, &config); err != nil {
			return nil, err
		}
		return &fleet.Team{
			ID:     1,
			Name:   "Test Team",
			Config: config,
			Secrets: []*fleet.EnrollSecret{
				{
					Secret: "some-team-secret",
				},
			},
		}, nil
	}

	return nil, errors.New("team not found")
}

func (MockClient) ListSoftwareTitles(query string) ([]fleet.SoftwareTitleListResult, error) {
	switch query {
	case "available_for_install=1&fleet_id=1&order_key=name":
		return []fleet.SoftwareTitleListResult{
			{
				ID:         1,
				Name:       "My Software Package",
				HashSHA256: ptr.String("software-package-hash"),
				Packages: []fleet.SoftwarePackageListItem{{
					InstallerID: 100,
					HashSHA256:  "software-package-hash",
					Name:        "my-software.pkg",
					Platform:    "darwin",
					Version:     "13.37",
				}},
			},
			{
				ID:           2,
				Name:         "My App Store App",
				AppStoreApps: []fleet.AppStoreAppListItem{{AppStoreID: "1234567890", Platform: fleet.MacOSPlatform}},
				HashSHA256:   new("app-store-app-hash"),
			},
			{
				ID:           6,
				Name:         "My Setup Experience App",
				AppStoreApps: []fleet.AppStoreAppListItem{{AppStoreID: "55566677778", Platform: fleet.AndroidPlatform, InstallDuringSetup: new(true)}},
				HashSHA256:   new("app-setup-experience-hash"),
			},
			{
				ID:           7,
				Name:         "My iOS Auto Update App",
				AppStoreApps: []fleet.AppStoreAppListItem{{AppStoreID: "9999888877", Platform: fleet.IOSPlatform}},
				HashSHA256:   new("ios-auto-update-hash"),
			},
			{
				ID:         8,
				Name:       "My FMA",
				HashSHA256: ptr.String("fma-package-hash"),
				Packages: []fleet.SoftwarePackageListItem{{
					Name:                 "my-fma.pkg",
					Platform:             "darwin",
					Version:              "1",
					FleetMaintainedAppID: ptr.Uint(1),
				}},
			},
			{
				ID:         9,
				Name:       "My Windows FMA",
				HashSHA256: ptr.String("win-fma-package-hash"),
				Packages: []fleet.SoftwarePackageListItem{{
					Name:                 "my-fma.msi",
					Platform:             "windows",
					Version:              "1",
					FleetMaintainedAppID: ptr.Uint(2),
				}},
			},
			{
				ID:         10,
				Name:       "Version Locked Name 0.1",
				HashSHA256: ptr.String("win-fma-3-package-hash"),
				Packages: []fleet.SoftwarePackageListItem{{
					Name:                 "my-fma.msi",
					Platform:             "windows",
					Version:              "1",
					FleetMaintainedAppID: ptr.Uint(3),
				}},
			},
			{
				ID:         11,
				Name:       "My Notify FMA",
				HashSHA256: new("notify-fma-package-hash"),
				Packages: []fleet.SoftwarePackageListItem{{
					Name:                 "my-notify-fma.pkg",
					Platform:             "darwin",
					Version:              "1",
					FleetMaintainedAppID: new(uint(4)),
				}},
			},
			{
				ID:         13,
				Name:       "My Deadline FMA",
				HashSHA256: new("deadline-fma-package-hash"),
				Packages: []fleet.SoftwarePackageListItem{{
					Name:                 "my-deadline-fma.pkg",
					Platform:             "darwin",
					Version:              "1",
					FleetMaintainedAppID: new(uint(5)),
				}},
			},
			{
				ID:           12,
				Name:         "My Multi-Version App",
				AppStoreApps: []fleet.AppStoreAppListItem{{AppStoreID: "4444333322", Platform: fleet.IOSPlatform}},
			},
			{
				ID:           14,
				Name:         "My Windows Store App",
				AppStoreApps: []fleet.AppStoreAppListItem{{AppStoreID: "9NBLGGH4NNS1", Platform: fleet.WindowsPlatform}},
			},
			{
				ID:           15,
				Name:         "My Windows Store Versions",
				AppStoreApps: []fleet.AppStoreAppListItem{{AppStoreID: "9WZDNCRFJ3TJ", Platform: fleet.WindowsPlatform}},
			},
		}, nil
	case "available_for_install=1&fleet_id=0&order_key=name":
		return []fleet.SoftwareTitleListResult{}, nil
	default:
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
}

func (c MockClient) GetFleetMaintainedApp(id uint) (*fleet.MaintainedApp, error) {
	apps, err := c.ListFleetMaintainedApps(0)
	if err != nil {
		return nil, err
	}
	for _, app := range apps {
		if app.ID == id {
			return &app, nil
		}
	}
	return &fleet.MaintainedApp{Slug: "foo/darwin"}, nil
}

func (MockClient) ListFleetMaintainedApps(teamID uint) ([]fleet.MaintainedApp, error) {
	return []fleet.MaintainedApp{
		{ID: 1, Slug: "fma1/darwin", Name: "My FMA", Platform: "darwin", UniqueIdentifier: "com.my.fma"},
		{ID: 2, Slug: "fma2/windows", Name: "My Windows FMA", Platform: "windows", UniqueIdentifier: "My Windows FMA"},
		{ID: 3, Slug: "fma3/windows", Name: "Version Locked Name 2.0", Platform: "windows", UniqueIdentifier: "Version Locked Name 2.0"},
		{ID: 4, Slug: "fma4/darwin", Name: "My Notify FMA", Platform: "darwin", UniqueIdentifier: "com.my.notifyfma"},
		{ID: 5, Slug: "fma5/darwin", Name: "My Deadline FMA", Platform: "darwin", UniqueIdentifier: "com.my.deadlinefma"},
	}, nil
}

// mockPolicyAutomations is the automation_type the server returns for each mock policy, which generate-gitops writes
// the calendar, conditional access, and webhook or ticket keys from.
var mockPolicyAutomations = map[string]fleet.PolicyAutomation{
	"Global Policy":               fleet.PolicyAutomationConditionalAccess,
	"Team Policy":                 fleet.PolicyAutomationConditionalAccess,
	"Team patch policy":           fleet.PolicyAutomationConditionalAccess,
	"Team VPP policy":             fleet.PolicyAutomationWebhookOrTicket,
	"Team Profile policy":         fleet.PolicyAutomationConfigurationProfile,
	"Team FMA install policy":     fleet.PolicyAutomationSoftware,
	"Team package install policy": fleet.PolicyAutomationSoftware,
	"Team force patch policy":     fleet.PolicyAutomationSoftware,
}

func (c MockClient) GetPolicies(teamID *uint) ([]*fleet.Policy, error) {
	policies, err := c.mockPolicies(teamID)
	for _, p := range policies {
		if a, ok := mockPolicyAutomations[p.Name]; ok {
			p.AutomationType = new(a)
		}
	}
	return policies, err
}

func (c MockClient) mockPolicies(teamID *uint) ([]*fleet.Policy, error) {
	if teamID == nil {
		return []*fleet.Policy{
			{
				PolicyData: fleet.PolicyData{
					ID:          1,
					Name:        "Global Policy",
					Query:       "SELECT * FROM global_policy WHERE id = 1",
					Resolution:  ptr.String("Do a global thing"),
					Description: "This is a global policy",
					Platform:    "darwin",
					LabelsIncludeAny: []fleet.LabelIdent{{
						LabelName: "Label A",
					}, {
						LabelName: "Label B",
					}},
					ConditionalAccessEnabled: true,
					Type:                     fleet.PolicyTypeDynamic,
				},
				InstallSoftware: &fleet.PolicySoftwareTitle{
					SoftwareTitleID:     1,
					SoftwareInstallerID: new(uint(100)),
				},
			},
			{
				PolicyData: fleet.PolicyData{
					ID:          2,
					Name:        "Global Policy Include All",
					Query:       "SELECT * FROM global_policy WHERE id = 2",
					Resolution:  ptr.String("Do another global thing"),
					Description: "This is a global policy with include_all scope",
					Platform:    "darwin",
					LabelsIncludeAll: []fleet.LabelIdent{{
						LabelName: "Label C",
					}, {
						LabelName: "Label D",
					}},
					LabelsExcludeAll: []fleet.LabelIdent{{
						LabelName: "Label E",
					}},
					Type: fleet.PolicyTypeDynamic,
				},
			},
		}, nil
	}
	policies := []*fleet.Policy{
		{
			PolicyData: fleet.PolicyData{
				ID:                       1,
				Name:                     "Team Policy",
				Query:                    "SELECT * FROM team_policy WHERE id = 1",
				Resolution:               ptr.String("Do a team thing"),
				Description:              "This is a team policy",
				Platform:                 "linux,windows",
				ConditionalAccessEnabled: true,
				Type:                     fleet.PolicyTypeDynamic,
			},
			RunScript: &fleet.PolicyScript{
				ID: 1,
			},
		},

		{
			PolicyData: fleet.PolicyData{
				ID:                       2,
				Name:                     "Team patch policy",
				Query:                    "SELECT * FROM team_policy WHERE id = 1",
				Resolution:               ptr.String("Do a team thing"),
				Description:              "This is a team patch policy",
				Platform:                 "linux,windows",
				ConditionalAccessEnabled: true,
				Type:                     fleet.PolicyTypePatch,
				PatchWhenClosed:          true,
			},
			PatchSoftware: &fleet.PolicySoftwareTitle{
				SoftwareTitleID: 8,
			},
		},
		{
			ID:                           6,
			Name:                         "My Notify FMA up to date",
			Resolution:                   new("Install the latest version from self-service"),
			Description:                  "This is a team patch policy that notifies before patching",
			Platform:                     "darwin",
			Type:                         fleet.PolicyTypePatch,
			NotifyBeforePatching:         true,
			ContinuousAutomationsEnabled: true,
			PatchSoftware: &fleet.PolicySoftwareTitle{
				SoftwareTitleID: 11,
			},
		},
		{
			ID:                           7,
			Name:                         "My Deadline FMA up to date",
			Resolution:                   new("Install the latest version from self-service"),
			Description:                  "This is a team patch policy with a patch deadline",
			Platform:                     "darwin",
			Type:                         fleet.PolicyTypePatch,
			PatchDeadline:                true,
			ContinuousAutomationsEnabled: true,
			PatchSoftware: &fleet.PolicySoftwareTitle{
				SoftwareTitleID: 13,
			},
		},
		{
			PolicyData: fleet.PolicyData{
				ID:          3,
				Name:        "Team VPP policy",
				Query:       "SELECT * FROM team_policy WHERE id = 3",
				Resolution:  ptr.String("Install the app"),
				Description: "This is a team policy with VPP app automation",
				Platform:    "darwin",
				Type:        fleet.PolicyTypeDynamic,
				Hidden:      true,
			},
			InstallSoftware: &fleet.PolicySoftwareTitle{
				SoftwareTitleID: 2,
			},
		},
		{
			PolicyData: fleet.PolicyData{
				ID:          4,
				Name:        "Team Profile policy",
				Query:       "SELECT * FROM team_policy WHERE id = 4",
				Resolution:  new("Nothing to do."),
				Description: "This is a team policy with configuration profile automation",
				Platform:    "darwin",
				Type:        fleet.PolicyTypeDynamic,
			},
			ResendConfigurationProfile: &fleet.PolicyProfile{
				Name: "Team Profile",
			},
		},
	}
	// Only add FMA and package install policies for actual teams, not unassigned.
	if *teamID != 0 {
		policies = append(
			policies,
			&fleet.Policy{
				PolicyData: fleet.PolicyData{
					ID:          4,
					Name:        "Team FMA install policy",
					Query:       "SELECT 1 FROM filevault_status WHERE status LIKE '%on%';",
					Resolution:  ptr.String("Install the FMA"),
					Description: "This is a team policy with FMA install automation",
					Platform:    "darwin",
					Type:        fleet.PolicyTypeDynamic,
				},
				InstallSoftware: &fleet.PolicySoftwareTitle{
					SoftwareTitleID: 8,
				},
			},
			&fleet.Policy{
				PolicyData: fleet.PolicyData{
					ID:          5,
					Name:        "Team package install policy",
					Query:       "SELECT 1 FROM mounts WHERE path = '/' AND CAST(blocks_available AS REAL) / blocks > 0.10;",
					Resolution:  ptr.String("Install the package"),
					Description: "This is a team policy with custom package install automation",
					Platform:    "linux,windows",
					Type:        fleet.PolicyTypeDynamic,
				},
				InstallSoftware: &fleet.PolicySoftwareTitle{
					SoftwareTitleID:     1,
					SoftwareInstallerID: new(uint(100)),
				},
			},
			&fleet.Policy{
				ID:          8,
				Name:        "Team force patch policy",
				Resolution:  new("Install the latest version from self-service"),
				Description: "This is a team patch policy that force patches",
				Platform:    "windows",
				Type:        fleet.PolicyTypePatch,
				ForcePatch:  true,
				PatchSoftware: &fleet.PolicySoftwareTitle{
					SoftwareTitleID: 10,
				},
				InstallSoftware: &fleet.PolicySoftwareTitle{
					SoftwareTitleID: 10,
				},
			},
		)
	}
	if c.WithMultiPackagePolicies {
		policies = append(
			policies,
			&fleet.Policy{
				ID:       20,
				Name:     "Team install policy for first package",
				Platform: "linux",
				Type:     fleet.PolicyTypeDynamic,
				InstallSoftware: &fleet.PolicySoftwareTitle{
					SoftwareTitleID:     14,
					SoftwareInstallerID: new(uint(200)),
				},
			},
			&fleet.Policy{
				ID:       21,
				Name:     "Team install policy for second package",
				Platform: "linux",
				Type:     fleet.PolicyTypeDynamic,
				InstallSoftware: &fleet.PolicySoftwareTitle{
					SoftwareTitleID:     14,
					SoftwareInstallerID: new(uint(201)),
				},
			},
			&fleet.Policy{
				ID:       22,
				Name:     "Team install policy for missing package",
				Platform: "linux",
				Type:     fleet.PolicyTypeDynamic,
				InstallSoftware: &fleet.PolicySoftwareTitle{
					SoftwareTitleID:     14,
					SoftwareInstallerID: new(uint(999)),
				},
			},
		)
	}
	return policies, nil
}

func (MockClient) GetQueries(teamID *uint, name *string) ([]fleet.Query, error) {
	if teamID == nil {
		return []fleet.Query{
			{
				ID:                 1,
				Name:               "Global Query",
				Query:              "SELECT * FROM os_version;",
				Description:        "This is a global query",
				Platform:           "darwin",
				Interval:           3600,
				ObserverCanRun:     true,
				AutomationsEnabled: true,
				LabelsIncludeAny: []fleet.LabelIdent{{
					LabelName: "Label A",
				}, {
					LabelName: "Label B",
				}},
				MinOsqueryVersion: "1.2.3",
				Logging:           "stdout",
			},
			{
				ID:                 2,
				Name:               "Global Query Include All",
				Query:              "SELECT * FROM users;",
				Description:        "This is a global query with include_all scope",
				Platform:           "darwin",
				Interval:           7200,
				ObserverCanRun:     false,
				AutomationsEnabled: false,
				LabelsIncludeAll: []fleet.LabelIdent{{
					LabelName: "Label C",
				}, {
					LabelName: "Label D",
				}},
				MinOsqueryVersion: "1.2.3",
				Logging:           "snapshot",
			},
		}, nil
	}
	return []fleet.Query{
		{
			ID:                 1,
			Name:               "Team Query",
			Query:              "SELECT * FROM plist WHERE path LIKE '/Users/%/Library/Preferences/com.apple.CloudSubscriptionFeatures.optIn.plist';",
			Description:        "This is a team query",
			Platform:           "linux,windows",
			Interval:           1800,
			ObserverCanRun:     false,
			AutomationsEnabled: true,
			MinOsqueryVersion:  "4.5.6",
			Logging:            "stderr",
		},
	}, nil
}

//nolint:gocritic // ignore captLocal
func (c MockClient) GetSoftwareTitleByID(ID uint, teamID *uint) (*fleet.SoftwareTitle, error) {
	switch ID {
	case 1:
		if *teamID != 1 {
			return nil, errors.New("team ID mismatch")
		}
		return &fleet.SoftwareTitle{
			ID: 1,
			Packages: []fleet.SoftwareInstaller{{
				LabelsIncludeAny: []fleet.SoftwareScopeLabel{{
					LabelName: "Label A",
				}, {
					LabelName: "Label B",
				}},
				PreInstallQuery:   "SELECT * FROM pre_install_query",
				InstallScript:     "foo",
				PostInstallScript: "bar",
				UninstallScript:   "baz",
				SelfService:       true,
				Platform:          cmp.Or(c.PackagePlatform, "darwin"),
				URL:               "https://example.com/download/my-software.pkg",
				Categories:        []string{"Browsers"},
			}},
			IconUrl: ptr.String("/api/icon1.png"),
		}, nil
	case 2:
		if *teamID != 1 {
			return nil, errors.New("team ID mismatch")
		}
		return &fleet.SoftwareTitle{
			ID: 2,
			AppStoreApps: []*fleet.VPPAppStoreApp{{
				VersionName: fleet.DefaultAppStoreAppVersionName,
				Platform:    fleet.MacOSPlatform,
				LabelsExcludeAny: []fleet.SoftwareScopeLabel{{
					LabelName: "Label C",
				}, {
					LabelName: "Label D",
				}},
				Categories: []string{"Productivity", "Utilities"},

				SelfService: true,
			}},
			IconUrl: ptr.String("/api/icon2.png"),
		}, nil
	case 6:
		if *teamID != 1 {
			return nil, errors.New("team ID mismatch")
		}
		return &fleet.SoftwareTitle{
			ID: 6,
			AppStoreApps: []*fleet.VPPAppStoreApp{{
				VersionName: fleet.DefaultAppStoreAppVersionName,
				AdamID:      "55566677778",
				Platform:    fleet.AndroidPlatform,
				LabelsIncludeAll: []fleet.SoftwareScopeLabel{
					{
						LabelName: "Label C",
					}, {
						LabelName: "Label D",
					},
				},
				SelfService:   true,
				Configuration: json.RawMessage(`{"managedConfiguration": "WORK_PROFILE_ALLOWED"}`),
			}},
			IconUrl: ptr.String("/api/icon3.png"),
		}, nil
	case 7:
		if *teamID != 1 {
			return nil, errors.New("team ID mismatch")
		}
		// The API wraps iOS/iPadOS configuration as a JSON-encoded string of
		// XML; mirror that here so generate-gitops can unwrap it.
		iosConfig, err := json.Marshal(`<dict><key>foo</key><string>bar</string></dict>`)
		if err != nil {
			return nil, err
		}
		return &fleet.SoftwareTitle{
			ID: 7,
			AppStoreApps: []*fleet.VPPAppStoreApp{{
				VersionName: fleet.DefaultAppStoreAppVersionName,
				AdamID:      "9999888877",
				Platform:    fleet.IOSPlatform,
				SelfService: false,
				LabelsIncludeAll: []fleet.SoftwareScopeLabel{
					{
						LabelName: "Label C",
					}, {
						LabelName: "Label D",
					},
				},
				Configuration: iosConfig,

				AutoUpdateEnabled:   new(true),
				AutoUpdateStartTime: new("01:00"),
				AutoUpdateEndTime:   new("03:00"),
			}},
			IconUrl: ptr.String("/api/icon4.png"),
			SoftwareAutoUpdateConfig: fleet.SoftwareAutoUpdateConfig{
				AutoUpdateEnabled:   ptr.Bool(true),
				AutoUpdateStartTime: ptr.String("01:00"),
				AutoUpdateEndTime:   ptr.String("03:00"),
			},
		}, nil
	case 12:
		if *teamID != 1 {
			return nil, errors.New("team ID mismatch")
		}
		productionConfig, err := json.Marshal(`<dict><key>env</key><string>production</string></dict>`)
		if err != nil {
			return nil, err
		}
		testConfig, err := json.Marshal(`<dict><key>env</key><string>test</string></dict>`)
		if err != nil {
			return nil, err
		}
		production := &fleet.VPPAppStoreApp{
			AdamID:              "4444333322",
			Platform:            fleet.IOSPlatform,
			VPPAppsTeamsID:      30,
			VersionName:         "Production",
			SelfService:         true,
			Categories:          []string{"Productivity"},
			LabelsExcludeAny:    []fleet.SoftwareScopeLabel{{LabelName: "Label C"}},
			Configuration:       productionConfig,
			AutoUpdateEnabled:   new(true),
			AutoUpdateStartTime: new("01:00"),
			AutoUpdateEndTime:   new("03:00"),
		}
		test := &fleet.VPPAppStoreApp{
			AdamID:           "4444333322",
			Platform:         fleet.IOSPlatform,
			VPPAppsTeamsID:   31,
			VersionName:      "Test",
			LabelsIncludeAny: []fleet.SoftwareScopeLabel{{LabelName: "Label C"}},
			Configuration:    testConfig,
		}
		return &fleet.SoftwareTitle{
			ID:                  12,
			AppStoreApps:        []*fleet.VPPAppStoreApp{production, test},
			AutoUpdateEnabled:   new(true),
			AutoUpdateStartTime: new("01:00"),
			AutoUpdateEndTime:   new("03:00"),
		}, nil
	case 8:
		return &fleet.SoftwareTitle{
			ID: 8,
			Packages: []fleet.SoftwareInstaller{{
				LabelsIncludeAny: []fleet.SoftwareScopeLabel{{
					LabelName: "Label A",
				}, {
					LabelName: "Label B",
				}},
				PreInstallQuery:      "SELECT * FROM pre_install_query",
				InstallScript:        "install",
				PostInstallScript:    "postinstall",
				UninstallScript:      "uninstall",
				SelfService:          true,
				Platform:             "darwin",
				URL:                  "https://example.com/download/my-software.pkg",
				Categories:           []string{"Browsers"},
				BundleIdentifier:     "com.my.fma",
				FleetMaintainedAppID: ptr.Uint(1),
			}},
			IconUrl:          ptr.String("/api/icon1.png"),
			BundleIdentifier: ptr.String("com.my.fma"),
		}, nil
	case 9:
		return &fleet.SoftwareTitle{
			ID:   9,
			Name: "My Windows FMA",
			Packages: []fleet.SoftwareInstaller{{
				LabelsIncludeAll: []fleet.SoftwareScopeLabel{
					{
						LabelName: "Label A",
					},
					{
						LabelName: "Label B",
					},
				},
				InstallScript:        "install",
				UninstallScript:      "uninstall",
				SelfService:          true,
				Platform:             "windows",
				FleetMaintainedAppID: ptr.Uint(2),
				PinnedVersion:        new("10.0"),
				// Mirrors the API, which returns the managed app open query while patch_when_closed is on.
				PreInstallQuery: "SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE name = 'My Windows FMA');",
				PatchPolicy: &fleet.PatchPolicyData{
					ID:                           1,
					Name:                         "Windows - My Windows FMA up to date",
					PatchWhenClosed:              true,
					ContinuousAutomationsEnabled: true,
				},
			}},
			IconUrl: ptr.String("/api/icon5.png"),
		}, nil
	case 10:
		return &fleet.SoftwareTitle{
			ID:   9,
			Name: "Version Locked Name 0.1",
			Packages: []fleet.SoftwareInstaller{{
				InstallScript:        "install",
				UninstallScript:      "uninstall",
				SelfService:          true,
				Platform:             "windows",
				FleetMaintainedAppID: ptr.Uint(3),
				PinnedVersion:        new("^123"),
			}},
		}, nil
	case 11:
		return &fleet.SoftwareTitle{
			ID:   11,
			Name: "My Notify FMA",
			Packages: []fleet.SoftwareInstaller{{
				InstallScript:        "install",
				UninstallScript:      "uninstall",
				Platform:             "darwin",
				FleetMaintainedAppID: new(uint(4)),
				// Mirrors the API, which returns the managed app open query while
				// notify_before_patching is on.
				PreInstallQuery: "SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE name = 'My Notify FMA');",
				PatchPolicy: &fleet.PatchPolicyData{
					ID:                           6,
					Name:                         "My Notify FMA up to date",
					NotifyBeforePatching:         true,
					ContinuousAutomationsEnabled: true,
				},
			}},
		}, nil
	case 13:
		return &fleet.SoftwareTitle{
			ID:   13,
			Name: "My Deadline FMA",
			Packages: []fleet.SoftwareInstaller{{
				InstallScript:        "install",
				UninstallScript:      "uninstall",
				Platform:             "darwin",
				FleetMaintainedAppID: new(uint(5)),
				// Mirrors the API, which returns the managed app open query while patch_deadline is on.
				PreInstallQuery: "SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE name = 'My Deadline FMA');",
				PatchPolicy: &fleet.PatchPolicyData{
					ID:                           7,
					Name:                         "My Deadline FMA up to date",
					PatchDeadline:                true,
					ContinuousAutomationsEnabled: true,
				},
			}},
		}, nil
	case 14:
		if *teamID != 1 {
			return nil, errors.New("team ID mismatch")
		}
		return &fleet.SoftwareTitle{
			ID: 14,
			AppStoreApps: []*fleet.VPPAppStoreApp{{
				AdamID:            "9NBLGGH4NNS1",
				Platform:          fleet.WindowsPlatform,
				VersionName:       fleet.DefaultAppStoreAppVersionName,
				InstallScript:     new("winget install --id $MICROSOFT_STORE_ID"),
				UninstallScript:   new(msstore.DefaultUninstallScript),
				PreInstallQuery:   new("SELECT 1 FROM os_version WHERE platform = 'windows';"),
				PostInstallScript: new("Get-AppxPackage $PACKAGE_ID"),
			}},
		}, nil
	case 15:
		if *teamID != 1 {
			return nil, errors.New("team ID mismatch")
		}
		return &fleet.SoftwareTitle{
			ID: 15,
			AppStoreApps: []*fleet.VPPAppStoreApp{{
				AdamID:            "9WZDNCRFJ3TJ",
				Platform:          fleet.WindowsPlatform,
				VPPAppsTeamsID:    40,
				VersionName:       "Pilot",
				SelfService:       true,
				InstallScript:     new("pilot install $MICROSOFT_STORE_ID"),
				UninstallScript:   new("pilot uninstall $PACKAGE_ID"),
				PreInstallQuery:   new("SELECT 1 FROM pilot;"),
				PostInstallScript: new("pilot postinstall"),
			}, {
				// Default scripts and empty fields, as the API returns them, write no files.
				AdamID:            "9WZDNCRFJ3TJ",
				Platform:          fleet.WindowsPlatform,
				VPPAppsTeamsID:    41,
				VersionName:       "Broad",
				InstallScript:     new(msstore.DefaultInstallScript),
				UninstallScript:   new(msstore.DefaultUninstallScript),
				PreInstallQuery:   new(""),
				PostInstallScript: new(""),
			}},
		}, nil
	default:
		return nil, errors.New("software title not found")
	}
}

func (MockClient) GetSoftwareTitleIcon(titleID uint, teamID uint) ([]byte, error) {
	return []byte(fmt.Sprintf("icon for title %d on team %d", titleID, teamID)), nil
}

func (MockClient) GetLabels(teamID uint) ([]*fleet.LabelSpec, error) {
	if teamID != 0 {
		return nil, nil // simulate no team-specific labels
	}

	return []*fleet.LabelSpec{{
		Name:                "Label A",
		Platform:            "linux,macos",
		Description:         "Label A description",
		LabelMembershipType: fleet.LabelMembershipTypeDynamic,
		Query:               "SELECT * FROM osquery_info",
	}, {
		Name:                "Label B",
		Description:         "Label B description",
		LabelMembershipType: fleet.LabelMembershipTypeManual,
		Hosts:               []string{"1", "2"},
	}, {
		Name:                "Label C",
		Description:         "Label C description",
		LabelMembershipType: fleet.LabelMembershipTypeHostVitals,
		HostVitalsCriteria:  ptr.RawMessage(json.RawMessage(`{"vital": "end_user_idp_group", "value": "some-group"}`)),
	}, {
		Name:                "Label D",
		Description:         "Label D description",
		Platform:            "linux",
		LabelMembershipType: fleet.LabelMembershipTypeDynamic,
		Query:               "SELECT 1",
	}}, nil
}

func (MockClient) ListCustomHostVitals(query string) ([]fleet.CustomHostVital, error) {
	return []fleet.CustomHostVital{
		{ID: 1, Name: "Asset tag"},
		{ID: 2, Name: "Department"},
	}, nil
}

func (MockClient) Me() (*fleet.User, error) {
	return &fleet.User{
		ID:         1,
		Name:       "Test User",
		Email:      "test@example.com",
		GlobalRole: ptr.String("admin"),
	}, nil
}

func (c MockClient) GetEULAMetadata() (*fleet.MDMEULA, error) {
	if c.WithoutEULAs {
		return nil, &client.NotFoundErr{}
	}
	name := "test.pdf"
	if c.EULAName != "" {
		name = c.EULAName
	}
	return &fleet.MDMEULA{
		Name:  name,
		Token: "test-eula-token",
	}, nil
}

func (MockClient) GetEULAContent(token string) ([]byte, error) {
	if token == "test-windows-eula-token" {
		return []byte("# Windows terms\n"), nil
	}
	return []byte("This is the EULA content."), nil
}

func (c MockClient) GetWindowsEULAMetadata() (*fleet.MDMEULA, error) {
	if c.WithoutEULAs {
		return nil, &client.NotFoundErr{}
	}
	name := "terms.md"
	if c.WindowsEULAName != "" {
		name = c.WindowsEULAName
	}
	return &fleet.MDMEULA{
		Name:  name,
		Token: "test-windows-eula-token",
	}, nil
}

func (MockClient) GetOrgLogoContent(mode fleet.OrgLogoMode) ([]byte, string, error) {
	// PNG magic bytes + filler so validators that sniff content type see it as a real PNG.
	return []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x01, 0x02, 0x03}, "image/png", nil
}

func (MockClient) GetSetupExperienceSoftware(platform string, teamID uint) ([]fleet.SoftwareTitleListResult, error) {
	if teamID == 1 {
		return []fleet.SoftwareTitleListResult{
			{
				ID:         1,
				Name:       "My Software Package",
				HashSHA256: ptr.String("software-package-hash"),
				Packages: []fleet.SoftwarePackageListItem{{
					InstallDuringSetup: new(true),
					Name:               "my-software.pkg",
					Platform:           "darwin",
					Version:            "13.37",
				}},
			},
			{
				ID:           6,
				Name:         "My Setup Experience App",
				AppStoreApps: []fleet.AppStoreAppListItem{{AppStoreID: "55566677778", Platform: fleet.AndroidPlatform, InstallDuringSetup: new(true)}},
				HashSHA256:   new("app-setup-experience-hash"),
			},
			{
				ID:   8,
				Name: "My FMA",
				Packages: []fleet.SoftwarePackageListItem{{
					InstallDuringSetup: new(true),
					Name:               "my-fma.pkg",
					Platform:           "darwin",
				}},
			},
			{
				ID:           12,
				Name:         "My Multi-Version App",
				AppStoreApps: []fleet.AppStoreAppListItem{{AppStoreID: "4444333322", Platform: fleet.IOSPlatform, InstallDuringSetup: new(true)}},
			},
		}, nil
	}
	if teamID == 2 {
		return []fleet.SoftwareTitleListResult{
			{
				ID:         1,
				Name:       "My Software Package",
				HashSHA256: ptr.String("software-package-hash"),
				Packages: []fleet.SoftwarePackageListItem{{
					InstallDuringSetup: new(false),
					Name:               "my-software.pkg",
					Platform:           "darwin",
					Version:            "13.37",
				}},
			},
			{
				ID:         2,
				Name:       "My Other Software Package",
				HashSHA256: ptr.String("software-package-hash"),
			},
		}, nil
	}
	if teamID == 0 || teamID == 3 || teamID == 4 || teamID == 5 {
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected team ID: %d", teamID)
}

func (MockClient) GetBootstrapPackageMetadata(teamID uint, forUpdate bool) (*fleet.MDMAppleBootstrapPackage, error) {
	if teamID == 3 {
		return &fleet.MDMAppleBootstrapPackage{
			Name: "Bootstrap Package for Team 1",
		}, nil
	}
	if teamID == 0 || teamID == 1 || teamID == 2 || teamID == 4 || teamID == 5 {
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected team ID: %d", teamID)
}

func (MockClient) GetSetupExperienceScript(teamID uint) (*fleet.Script, error) {
	if teamID == 4 {
		return &fleet.Script{
			Name: "Setup Experience Script for Team 1",
		}, nil
	}
	if teamID == 0 || teamID == 1 || teamID == 2 || teamID == 3 || teamID == 5 {
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected team ID: %d", teamID)
}

func (MockClient) GetAppleMDMEnrollmentProfile(teamID uint) (*fleet.MDMAppleSetupAssistant, error) {
	if teamID == 5 {
		return &fleet.MDMAppleSetupAssistant{
			Name: "Apple MDM Enrollment Profile for Team 1",
		}, nil
	}
	if teamID == 0 || teamID == 1 || teamID == 2 || teamID == 3 || teamID == 4 {
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected team ID: %d", teamID)
}

func (MockClient) GetMicrosoftGraphCredentials() ([]*fleet.MicrosoftGraphCredentialMetadata, error) {
	return nil, nil
}

// graphCredClient returns one stored credential, as the endpoint does once one is configured. A read carries no
// secret, so generate-gitops has none to emit and must write a placeholder instead.
type graphCredClient struct{ MockClient }

func (graphCredClient) GetMicrosoftGraphCredentials() ([]*fleet.MicrosoftGraphCredentialMetadata, error) {
	return []*fleet.MicrosoftGraphCredentialMetadata{{
		TenantID: "5b1fc5b6-9502-4cf9-90cf-d0b656eaf7a4",
		ClientID: "122349c0-2458-448d-a9ae-f40b81a63213",
	}}, nil
}

func (MockClient) GetCertificateAuthoritiesSpec(includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
	res := fleet.GroupedCertificateAuthorities{
		DigiCert: []fleet.DigiCertCA{
			{
				Name:                  "some-digicert-name",
				URL:                   "https://some-digicert-url.com",
				APIToken:              maskSecret("some-digicert-api-token", includeSecrets),
				ProfileID:             "some-digicert-profile-id",
				CertificateCommonName: "some-digicert-certificate-common-name",
				CertificateUserPrincipalNames: []string{
					"some-digicert-certificate-user-principal-name",
					"some-other-digicert-certificate-user-principal-name",
				},
				CertificateSeatID: "some-digicert-certificate-seat-id",
			},
		},
		NDESSCEP: &fleet.NDESSCEPProxyCA{
			URL:      "https://some-ndes-scep-proxy-url.com",
			AdminURL: "https://some-ndes-admin-url.com",
			Username: "some-ndes-username",
			Password: maskSecret("some-ndes-password", includeSecrets),
		},
		CustomScepProxy: []fleet.CustomSCEPProxyCA{
			{
				Name:      "some-custom-scep-proxy-name",
				URL:       "https://some-custom-scep-proxy-url.com",
				Challenge: maskSecret("some-custom-scep-proxy-challenge", includeSecrets),
			},
		},
		Hydrant: []fleet.HydrantCA{
			{
				Name:         "some-hydrant-name",
				URL:          "https://some-hydrant-url.com",
				ClientID:     "some-hydrant-client-id",
				ClientSecret: maskSecret("some-hydrant-client-secret", includeSecrets),
			},
		},
		EST: []fleet.ESTProxyCA{
			{
				Name:     "some-est-name",
				URL:      "https://some-est-url.example.com",
				Username: "some-est-username",
				Password: maskSecret("some-est-password", includeSecrets),
			},
		},
		Smallstep: []fleet.SmallstepSCEPProxyCA{
			{
				Name:         "some-smallstep-name",
				URL:          "https://some-smallstep-url.com",
				ChallengeURL: "https://some-smallstep-challenge-url.com",
				Username:     "some-smallstep-username",
				Password:     maskSecret("some-smallstep-password", includeSecrets),
			},
		},
		EJBCA: []fleet.EJBCA{
			{
				Name:                          "some-ejbca-name",
				URL:                           "https://some-ejbca-url.com",
				TrustCABundlePEM:              "-----BEGIN CERTIFICATE-----\nsome-ejbca-trust-bundle\n-----END CERTIFICATE-----\n",
				CertificateAuthorityName:      "some-ejbca-certificate-authority-name",
				CertificateProfileName:        "some-ejbca-certificate-profile-name",
				EndEntityProfileName:          "some-ejbca-end-entity-profile-name",
				CertificateCommonName:         "some-ejbca-certificate-common-name",
				UsernameTemplate:              "some-ejbca-username-template",
				CertificateUserPrincipalNames: []string{"some-ejbca-certificate-user-principal-name"},
			},
		},
		GoogleCAS: []fleet.GoogleCASCA{
			{
				Name:       "some-google-cas-name",
				Project:    "some-google-cas-project",
				Location:   "us-central1",
				CAPool:     "some-google-cas-pool",
				APIKeyJSON: fleet.GoogleCASKeyJSON(maskSecret(`{"type":"service_account"}`, includeSecrets)),
			},
		},
	}

	return &res, nil
}

func (MockClient) GetCertificateTemplates(teamID string) ([]*fleet.CertificateTemplateResponseSummary, error) {
	var res []*fleet.CertificateTemplateResponseSummary
	if teamID == "1" {
		res = []*fleet.CertificateTemplateResponseSummary{
			{
				ID:                       1,
				CertificateAuthorityName: "DIGIDOO",
				Name:                     "my_certypoo",
				SubjectName:              "CN=OU=$FLEET_VAR_HOST_UUID/ST=$FLEET_VAR_HOST_HARDWARE_SERIAL",
				SubjectAlternativeName:   "DNS=wifi.example.com, UPN=$FLEET_VAR_HOST_END_USER_IDP_USERNAME",
			},
		}
	}
	return res, nil
}

func (c *MockClient) GetVPPTokens() ([]*fleet.VPPTokenDB, error) {
	if c.WithoutVPP {
		return nil, nil
	}
	return []*fleet.VPPTokenDB{
		{
			ID:       1,
			Location: "Fleet Device Management Inc.",
			Teams: []fleet.TeamTuple{
				{ID: 1, Name: "💻 Workstations"},
				{ID: 2, Name: "💻🐣 Workstations (canary)"},
				{ID: 3, Name: "📱🏢 Company-owned mobile devices"},
				{ID: 4, Name: "📱🔐 Personal mobile devices"},
			},
		},
	}, nil
}

func (c *MockClient) GetPatchDeadlineSettings(teamID uint) (*fleet.PatchDeadlineSettings, error) {
	c.PatchDeadlineCalls++
	if teamID == 1 {
		return &fleet.PatchDeadlineSettings{TeamID: 1, Days: []string{"monday", "thursday"}, Time: "09:30"}, nil
	}
	return fleet.DefaultPatchDeadlineSettings(teamID), nil
}

func maskSecret(value string, shouldShowSecret bool) string {
	if shouldShowSecret {
		return value
	}
	return "********"
}

func compareDirs(t *testing.T, sourceDir, targetDir string) {
	err := filepath.WalkDir(sourceDir, func(srcPath string, d os.DirEntry, walkErr error) error {
		if d.IsDir() {
			return nil
		}

		relPath, err := filepath.Rel(sourceDir, srcPath)
		require.NoError(t, err, "Error getting relative path: %v", err)
		// Patch these files because Go can't zip the module with emojis in the filename.
		// The actual outputted file will have the emoji, but the testdata file can't.
		relPath = strings.Replace(relPath, "team-a-thumbsup", "team-a-👍", 1)

		tgtPath := filepath.Join(targetDir, relPath)

		targetInfo, err := os.Stat(tgtPath)
		require.NoError(t, err, "Error getting target file info: %v", err)
		require.False(t, targetInfo.IsDir(), "Expected file but found directory: %s", tgtPath)

		srcData, err := os.ReadFile(srcPath)
		require.NoError(t, err, "Error reading source file: %v", err)

		tgtData, err := os.ReadFile(tgtPath)
		require.NoError(t, err, "Error reading target file: %v", err)

		require.Equal(t, string(srcData), string(tgtData), "File contents do not match for %s", relPath)

		return nil
	})
	if err != nil {
		t.Fatalf("Error walking source directory: %v", err)
	}
}

func configureFMAManifestServer(t *testing.T) {
	manifestServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "apps.json") {
			data := json.RawMessage(`{"version": 2, "apps": [{"name": "My FMA", "slug": "fma1/darwin", "platform": "darwin", "unique_identifier": "com.my.fma"}, {"name": "My Windows FMA", "slug": "fma2/windows", "platform": "windows", "unique_identifier": "My Windows FMA"}, {"name": "Version Locked Name 2.0", "slug": "fma3/windows", "platform": "windows", "unique_identifier": "Version Locked Name 2.0"}, {"name": "My Notify FMA", "slug": "fma4/darwin", "platform": "darwin", "unique_identifier": "com.my.notifyfma"}, {"name": "My Deadline FMA", "slug": "fma5/darwin", "platform": "darwin", "unique_identifier": "com.my.deadlinefma"}]}`)
			err := json.NewEncoder(w).Encode(data)
			require.NoError(t, err)
			return
		}

		slug := strings.TrimPrefix(strings.TrimSuffix(r.URL.Path, ".json"), "/")

		var versions []*ma.FMAManifestApp
		versions = append(versions, &ma.FMAManifestApp{
			Version: "1",
			Queries: ma.FMAQueries{
				Exists: "SELECT 1 FROM osquery_info;",
			},
			InstallScriptRef:   "install_ref",
			UninstallScriptRef: "uninstall_ref",

			DefaultCategories: []string{"Productivity"},
			Slug:              slug,
		})

		manifest := ma.FMAManifestFile{
			Versions: versions,
			Refs: map[string]string{
				"install_ref":   "install",
				"uninstall_ref": "uninstall",
			},
		}

		err := json.NewEncoder(w).Encode(manifest)
		require.NoError(t, err)
	}))
	t.Cleanup(manifestServer.Close)
	dev_mode.SetOverride("FLEET_DEV_MAINTAINED_APPS_BASE_URL", manifestServer.URL, t)
}

func TestGenerateGitops(t *testing.T) {
	configureFMAManifestServer(t)
	fleetClient := &MockClient{}
	action := createGenerateGitopsAction(fleetClient)
	buf := new(bytes.Buffer)
	tempDir := os.TempDir() + "/" + uuid.New().String()
	flagSet := flag.NewFlagSet("test", flag.ContinueOnError)
	flagSet.String("dir", tempDir, "")

	cliContext := cli.NewContext(&cli.App{
		Name:      "test",
		Usage:     "test",
		Writer:    buf,
		ErrWriter: buf,
	}, flagSet, nil)
	err := action(cliContext)
	require.NoError(t, err, buf.String())

	compareDirs(t, "./testdata/generateGitops/test_dir_premium", tempDir)

	t.Cleanup(func() {
		if err := os.RemoveAll(tempDir); err != nil {
			t.Fatalf("failed to remove temp dir: %v", err)
		}
	})
}

func TestGenerateGitopsWithAssets(t *testing.T) {
	configureFMAManifestServer(t)
	fleetClient := &MockClient{WithAssets: true}
	action := createGenerateGitopsAction(fleetClient)
	buf := new(bytes.Buffer)
	tempDir := os.TempDir() + "/" + uuid.New().String()
	flagSet := flag.NewFlagSet("test", flag.ContinueOnError)
	flagSet.String("dir", tempDir, "")

	cliContext := cli.NewContext(&cli.App{
		Name:      "test",
		Usage:     "test",
		Writer:    buf,
		ErrWriter: buf,
	}, flagSet, nil)
	require.NoError(t, action(cliContext), buf.String())
	t.Cleanup(func() { _ = os.RemoveAll(tempDir) })

	var sawAssetsSection, sawAssetFile bool
	require.NoError(t, filepath.Walk(tempDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		b, err := os.ReadFile(path) //nolint:gosec // reading files under a temp dir created by this test
		if err != nil {
			return err
		}
		content := string(b)
		if strings.Contains(filepath.ToSlash(path), "/assets/") && strings.HasSuffix(path, ".json") {
			sawAssetFile = true
			require.Contains(t, content, "com.apple.asset.data")
		}
		if strings.Contains(content, "assets:") && strings.Contains(content, "/assets/") {
			sawAssetsSection = true
		}
		return nil
	}))
	require.True(t, sawAssetsSection, "expected an assets: section referencing an assets/ path")
	require.True(t, sawAssetFile, "expected a DDM asset json file to be written")
}

func TestGenerateGitopsWithActivations(t *testing.T) {
	configureFMAManifestServer(t)
	// Plain team name: the emoji one slugs the directory but not the YAML
	// reference, which would break the resolve check below for unrelated reasons.
	fleetClient := &MockClient{WithActivations: true, TeamNameOverride: "team-a"}
	action := createGenerateGitopsAction(fleetClient)
	buf := new(bytes.Buffer)
	tempDir := os.TempDir() + "/" + uuid.New().String()
	flagSet := flag.NewFlagSet("test", flag.ContinueOnError)
	flagSet.String("dir", tempDir, "")

	cliContext := cli.NewContext(&cli.App{
		Name:      "test",
		Usage:     "test",
		Writer:    buf,
		ErrWriter: buf,
	}, flagSet, nil)
	require.NoError(t, action(cliContext), buf.String())
	t.Cleanup(func() { _ = os.RemoveAll(tempDir) })

	// The emitted path is relative to the YAML holding it, so resolving it from
	// there is what proves gitops can read back what generate-gitops wrote.
	var refs int
	require.NoError(t, filepath.Walk(tempDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || filepath.Ext(path) != ".yml" {
			return err
		}
		b, err := os.ReadFile(path) //nolint:gosec // reading files under a temp dir created by this test
		if err != nil {
			return err
		}
		for line := range strings.SplitSeq(string(b), "\n") {
			_, ref, found := strings.Cut(strings.TrimSpace(line), "activation:")
			if !found {
				continue
			}
			ref = strings.TrimSpace(ref)
			require.Contains(t, ref, "/activations/", "activation should live in its own directory")

			resolved := filepath.Join(filepath.Dir(path), ref)
			contents, err := os.ReadFile(resolved) //nolint:gosec // path derived from the temp dir above
			require.NoError(t, err, "activation %q referenced by %s does not resolve", ref, path)
			require.Contains(t, string(contents), "com.apple.activation.simple")
			refs++
		}
		return nil
	}))
	require.Equal(t, 1, refs, "expected the declaration's activation to be referenced exactly once")
}

func TestGenerateGitopsWithoutMDM(t *testing.T) {
	configureFMAManifestServer(t)
	fleetClient := &MockClient{WithoutMDM: true}
	action := createGenerateGitopsAction(fleetClient)
	buf := new(bytes.Buffer)
	tempDir := os.TempDir() + "/" + uuid.New().String()
	flagSet := flag.NewFlagSet("test", flag.ContinueOnError)
	flagSet.String("dir", tempDir, "")

	cliContext := cli.NewContext(&cli.App{
		Name:      "test",
		Usage:     "test",
		Writer:    buf,
		ErrWriter: buf,
	}, flagSet, nil)
	err := action(cliContext)
	require.NoError(t, err, buf.String()) // just checking for success to verify #33667

	t.Cleanup(func() {
		if err := os.RemoveAll(tempDir); err != nil {
			t.Fatalf("failed to remove temp dir: %v", err)
		}
	})
}

func TestGenerateGitopsWindowsEULA(t *testing.T) {
	configureFMAManifestServer(t)

	cases := []struct {
		name                          string
		eulaName, windowsName         string
		wantEULAPath, wantWindowsPath string
	}{
		{
			// Names are what the uploader sent; "\" is a separator on Windows.
			"names carrying paths", `..\..\..\Startup\run.pdf`, "../../agreement.md",
			"lib/eula/run.pdf", "lib/eula/agreement.md",
		},
		{"names that collide", "terms.md", "terms.md", "lib/eula/terms.md", "lib/eula/windows-terms.md"},
		{"names that differ only in case", "Terms.md", "terms.md", "lib/eula/Terms.md", "lib/eula/windows-terms.md"},
		{"characters windows rejects", "eula.pdf", `Terms: v2?.md`, "lib/eula/eula.pdf", "lib/eula/Terms- v2-.md"},
		// Names Windows can't write fall back to the default name.
		{"names windows reserves", "CON.pdf", "lpt1.md", "lib/eula/eula.pdf", "lib/eula/terms.md"},
		{"names ending in a dot", "agreement.pdf.", "terms v2.md.", "lib/eula/eula.pdf", "lib/eula/terms.md"},
		{"names too long to write", strings.Repeat("é", 120) + ".pdf", "terms.md", "lib/eula/eula.pdf", "lib/eula/terms.md"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tempDir := runGenerateGitopsToDir(t, &MockClient{EULAName: tc.eulaName, WindowsEULAName: tc.windowsName})

			defaultYML, err := os.ReadFile(filepath.Join(tempDir, "default.yml"))
			require.NoError(t, err)
			assert.Contains(t, string(defaultYML), "end_user_license_agreement: ./"+tc.wantEULAPath)
			assert.Contains(t, string(defaultYML), "windows_eula: ./"+tc.wantWindowsPath)

			content, err := os.ReadFile(filepath.Join(tempDir, filepath.FromSlash(tc.wantWindowsPath)))
			require.NoError(t, err)
			assert.Equal(t, "# Windows terms\n", string(content))
			_, err = os.Stat(filepath.Join(tempDir, filepath.FromSlash(tc.wantEULAPath)))
			require.NoError(t, err)
		})
	}
}

func TestGenerateGitopsWithoutEULAs(t *testing.T) {
	configureFMAManifestServer(t)
	tempDir := runGenerateGitopsToDir(t, &MockClient{WithoutEULAs: true})

	defaultYML, err := os.ReadFile(filepath.Join(tempDir, "default.yml"))
	require.NoError(t, err)
	assert.NotContains(t, string(defaultYML), "lib/eula")
	_, err = os.Stat(filepath.Join(tempDir, "lib", "eula"))
	require.ErrorIs(t, err, os.ErrNotExist)
}

// runGenerateGitopsToDir runs generate-gitops against client and returns the directory it wrote to.
func runGenerateGitopsToDir(t *testing.T, client *MockClient) string {
	t.Helper()
	buf := new(bytes.Buffer)
	dir := t.TempDir()
	flagSet := flag.NewFlagSet("test", flag.ContinueOnError)
	flagSet.String("dir", dir, "")
	cliContext := cli.NewContext(&cli.App{Name: "test", Usage: "test", Writer: buf, ErrWriter: buf}, flagSet, nil)
	require.NoError(t, createGenerateGitopsAction(client)(cliContext), buf.String())
	return dir
}

func TestGenerateGitopsScriptAndAssetFileNames(t *testing.T) {
	configureFMAManifestServer(t)

	cases := []struct {
		name        string
		scriptNames []string
		assetName   string
		wantScripts []string
		wantAsset   string
	}{
		{"plain names", []string{"Clean up (v2).ps1"}, "Wi-Fi data", []string{"scripts/Clean up (v2).ps1"}, "assets/Wi-Fi data.json"},
		{"slashes", []string{"tools/v2/cleanup.ps1"}, "wifi/office", []string{"scripts/tools-v2-cleanup.ps1"}, "assets/wifi-office.json"},
		{"backslashes", []string{`tools\v2\cleanup.ps1`}, `wifi\office`, []string{"scripts/tools-v2-cleanup.ps1"}, "assets/wifi-office.json"},
		// The name that already was a file name keeps it.
		{
			"names that match once replaced", []string{"tools/cleanup.sh", "tools-cleanup.sh", `tools\cleanup.sh`}, "wifi",
			[]string{"scripts/tools-cleanup-2.sh", "scripts/tools-cleanup.sh", "scripts/tools-cleanup-3.sh"}, "assets/wifi.json",
		},
		// macOS and Windows file systems ignore case.
		{
			"names that differ only in case once replaced", []string{"Tools/cleanup.sh", "tools-cleanup.sh"}, "wifi",
			[]string{"scripts/Tools-cleanup-2.sh", "scripts/tools-cleanup.sh"}, "assets/wifi.json",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := runGenerateGitopsToDir(t, &MockClient{WithAssets: true, ScriptNames: tc.scriptNames, AssetName: tc.assetName})

			fleetYML, err := os.ReadFile(filepath.Join(dir, "fleets", "team-a-👍.yml"))
			require.NoError(t, err)
			const lib = "lib/team-a-👍/"
			assert.Contains(t, string(fleetYML), `"../`+lib+tc.wantAsset+`"`)
			_, err = os.Stat(filepath.Join(dir, filepath.FromSlash(lib+tc.wantAsset)))
			require.NoError(t, err)

			for i, want := range tc.wantScripts {
				assert.Contains(t, string(fleetYML), `"../`+lib+want+`"`)
				script, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(lib+want)))
				require.NoError(t, err)
				assert.Equal(t, fmt.Sprintf("script %d", 100+i), string(script))
			}
		})
	}
}

func TestGenerateGitopsInvalidOutputPath(t *testing.T) {
	configureFMAManifestServer(t)
	buf := new(bytes.Buffer)
	dir := filepath.Join(t.TempDir(), "out")
	flagSet := flag.NewFlagSet("test", flag.ContinueOnError)
	flagSet.String("dir", dir, "")
	cliContext := cli.NewContext(&cli.App{Name: "test", Usage: "test", Writer: buf, ErrWriter: buf}, flagSet, nil)

	// The platform becomes part of the install script's file name.
	require.Error(t, createGenerateGitopsAction(&MockClient{PackagePlatform: `dar\win`})(cliContext))
	assert.Contains(t, buf.String(), "is not a valid path in the output directory")
	_, err := os.Stat(dir)
	require.ErrorIs(t, err, os.ErrNotExist, "nothing should be written")
}

func TestValidateOutputPaths(t *testing.T) {
	for _, path := range []string{"default.yml", "fleets/team-a.yml", "lib/scripts/Clean up (v2).ps1"} {
		require.NoError(t, validateOutputPaths(map[string]any{path: ""}), path)
	}
	for _, path := range []string{"../a.sh", "/tmp/a.sh", `lib\scripts\a.ps1`, ""} {
		require.Error(t, validateOutputPaths(map[string]any{path: ""}), path)
	}
}

func TestGenerateGitopsFree(t *testing.T) {
	fleetClient := &MockClient{}
	fleetClient.IsFree = true
	action := createGenerateGitopsAction(fleetClient)
	buf := new(bytes.Buffer)
	tempDir := os.TempDir() + "/" + uuid.New().String()
	flagSet := flag.NewFlagSet("test", flag.ContinueOnError)
	flagSet.String("dir", tempDir, "")

	cliContext := cli.NewContext(&cli.App{
		Name:      "test",
		Usage:     "test",
		Writer:    buf,
		ErrWriter: buf,
	}, flagSet, nil)
	err := action(cliContext)
	require.NoError(t, err, buf.String())

	compareDirs(t, "./testdata/generateGitops/test_dir_free", tempDir)

	t.Cleanup(func() {
		if err := os.RemoveAll(tempDir); err != nil {
			t.Fatalf("failed to remove temp dir: %v", err)
		}
	})
}

// noSoftwareMockClient has no software titles, so no patch policies either.
type noSoftwareMockClient struct {
	*MockClient
}

func (noSoftwareMockClient) ListSoftwareTitles(string) ([]fleet.SoftwareTitleListResult, error) {
	return []fleet.SoftwareTitleListResult{}, nil
}

func (noSoftwareMockClient) GetPolicies(*uint) ([]*fleet.Policy, error) {
	return nil, nil
}

func generateGitopsInto(t *testing.T, client generateGitopsClient, boolFlags ...string) (string, string) {
	t.Helper()
	buf := new(bytes.Buffer)
	dir := t.TempDir()
	flagSet := flag.NewFlagSet("test", flag.ContinueOnError)
	flagSet.String("dir", dir, "")
	for _, f := range boolFlags {
		flagSet.Bool(f, true, "")
	}
	cliContext := cli.NewContext(&cli.App{Name: "test", Usage: "test", Writer: buf, ErrWriter: buf}, flagSet, nil)
	require.NoError(t, createGenerateGitopsAction(client)(cliContext), buf.String())
	return dir, buf.String()
}

func TestUnescapeUnicodeU8(t *testing.T) {
	for _, tt := range []struct{ name, in, want string }{
		{"emoji", `"\U0001F44D"`, `"👍"`},
		{"adjacent", `"\U0001F44D\U0001F44D"`, `"👍👍"`},
		{"highest", `"\U0010FFFF"`, "\"\U0010FFFF\""},
		{"line break", `\U0000000A`, `\U0000000A`},
		{"space", `\U00000020`, `\U00000020`},
		{"quote", `\U00000022`, `\U00000022`},
		{"highest that isn't decoded", `\U0000FFFF`, `\U0000FFFF`},
		{"above the Unicode range", `\U00110000`, `\U00110000`},
		{"largest", `\UFFFFFFFF`, `\UFFFFFFFF`},
		{"escaped backslash", `"\\U0001F44D"`, `"\\U0001F44D"`},
		{"escaped backslash and emoji", `"\\U0001F44D \U0001F44D"`, `"\\U0001F44D 👍"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, string(unescapeUnicodeU8([]byte(tt.in))))
		})
	}
}

type policyDescriptionMockClient struct {
	*MockClient
	description string
}

func (c policyDescriptionMockClient) GetPolicies(*uint) ([]*fleet.Policy, error) {
	return []*fleet.Policy{{ID: 1, Name: "Policy", Query: "SELECT 1", Description: c.description}}, nil
}

func TestGenerateGitopsKeepsText(t *testing.T) {
	configureFMAManifestServer(t)

	export := func(t *testing.T, description string) (topLevel, policy map[string]any) {
		dir, _ := generateGitopsInto(t, policyDescriptionMockClient{&MockClient{}, description})
		b, err := os.ReadFile(filepath.Join(dir, "default.yml"))
		require.NoError(t, err)
		require.NoError(t, yaml.Unmarshal(b, &topLevel))
		policies, ok := topLevel["policies"].([]any)
		require.True(t, ok)
		require.Len(t, policies, 1)
		policy, ok = policies[0].(map[string]any)
		require.True(t, ok)
		return topLevel, policy
	}
	wantTopLevel, wantPolicy := export(t, "plain")

	for _, description := range []string{
		`first\U0000000A\U00000020\U00000020second:\U00000020third`,
		`first\U0000000Asecond:\U0000000A\U00000020\U00000020third:\U00000020fourth`,
		`first\U0000000Asecond:\U00000020third`,
		`typed \U0001F44D and 👍`,
		`👍👍 "q" \ 👍`,
		`a:null`,
		`a:""`,
		`a:[]`,
		`a:{}`,
	} {
		t.Run(description, func(t *testing.T) {
			topLevel, policy := export(t, description)
			wantPolicy["description"] = description
			require.Equal(t, wantPolicy, policy)
			wantTopLevel["policies"] = []any{wantPolicy}
			require.Equal(t, wantTopLevel, topLevel)
		})
	}
}

type softwareNameMockClient struct {
	*MockClient
	name string
}

func (c softwareNameMockClient) ListSoftwareTitles(query string) ([]fleet.SoftwareTitleListResult, error) {
	titles, err := c.MockClient.ListSoftwareTitles(query)
	for i := range titles {
		titles[i].Name = c.name
	}
	return titles, err
}

func (c softwareNameMockClient) GetSoftwareTitleByID(id uint, teamID *uint) (*fleet.SoftwareTitle, error) {
	title, err := c.MockClient.GetSoftwareTitleByID(id, teamID)
	if title != nil {
		title.Name = c.name
	}
	return title, err
}

func TestGenerateGitopsKeepsSoftwareNames(t *testing.T) {
	configureFMAManifestServer(t)

	export := func(name string) (string, map[string]any) {
		dir, _ := generateGitopsInto(t, softwareNameMockClient{&MockClient{}, name})
		b, err := os.ReadFile(filepath.Join(dir, "fleets", "team-a-👍.yml"))
		require.NoError(t, err)
		var parsed map[string]any
		require.NoError(t, yaml.Unmarshal(b, &parsed), string(b))
		return string(b), parsed
	}
	_, want := export("plain")

	const name = `first\U0000000Asecond:\U00000020third\U00000020#`
	contents, got := export(name)
	require.Contains(t, contents, "# "+name+" (my-software.pkg)")
	// The names are also part of file paths, so only the keys are the same.
	require.ElementsMatch(t, slices.Collect(maps.Keys(want)), slices.Collect(maps.Keys(got)))
}

func TestGenerateGitopsPatchDeadlineSettings(t *testing.T) {
	configureFMAManifestServer(t)

	t.Run("fleet without software", func(t *testing.T) {
		client := noSoftwareMockClient{&MockClient{}}
		dir, _ := generateGitopsInto(t, client)

		for file, want := range map[string]map[string]any{
			"fleets/team-a-👍.yml":   {"days": []any{"monday", "thursday"}, "time": "09:30"},
			"fleets/unassigned.yml": {"days": []any{"tuesday"}, "time": "17:00"},
		} {
			b, err := os.ReadFile(filepath.Join(dir, file))
			require.NoError(t, err)
			var parsed map[string]any
			require.NoError(t, yaml.Unmarshal(b, &parsed))
			require.Equal(t, map[string]any{"patch_deadline_settings": want}, parsed["software"], file)
			// time must stay a quoted string, or applying the file hits the quotes error.
			require.Contains(t, string(b), fmt.Sprintf("time: %q", want["time"]), file)
			require.NotContains(t, string(b), "fleet_id", file)
		}
	})

	t.Run("free tier", func(t *testing.T) {
		client := &MockClient{IsFree: true}
		dir, _ := generateGitopsInto(t, client)

		require.Zero(t, client.PatchDeadlineCalls)
		b, err := os.ReadFile(filepath.Join(dir, "default.yml"))
		require.NoError(t, err)
		require.NotContains(t, string(b), "patch_deadline_settings")
	})
}

func TestGenerateGitopsExceptions(t *testing.T) {
	configureFMAManifestServer(t)

	const teamFile = "fleets/team-a-👍.yml"
	readYAML := func(t *testing.T, dir, file string) map[string]any {
		b, err := os.ReadFile(filepath.Join(dir, file))
		require.NoError(t, err)
		var doc map[string]any
		require.NoError(t, yaml.Unmarshal(b, &doc))
		return doc
	}
	// The keys fleetctl gitops rejects for each excepted type.
	keysByType := map[string][][2]string{
		"labels":   {{"default.yml", "labels"}, {teamFile, "labels"}},
		"secrets":  {{"default.yml", "org_settings.secrets"}, {teamFile, "settings.secrets"}},
		"software": {{teamFile, "software"}, {"fleets/unassigned.yml", "software"}},
	}
	isExcepted := func(e fleet.GitOpsExceptions, typ string) bool {
		return map[string]bool{"labels": e.Labels, "secrets": e.Secrets, "software": e.Software}[typ]
	}
	leftOutNote := func(typ string) string {
		return fmt.Sprintf("%q is excepted from GitOps management and was left out", typ)
	}
	// Not Unassigned: the mock returns the fleet's patch policy for it too, so an
	// Unassigned-only run fails on software it doesn't have.
	fleetByFile := map[string]string{"default.yml": "", teamFile: "Team A 👍"}
	printKey := func(t *testing.T, client generateGitopsClient, fleetName, key string) string {
		buf := new(bytes.Buffer)
		flagSet := flag.NewFlagSet("test", flag.ContinueOnError)
		flagSet.String("key", key, "")
		flagSet.String(fleetFlagName, fleetName, "")
		require.NoError(t, createGenerateGitopsAction(client)(cli.NewContext(&cli.App{Name: "test", Usage: "test", Writer: buf, ErrWriter: buf}, flagSet, nil)), buf.String())
		return buf.String()
	}

	baseDir, _ := generateGitopsInto(t, &MockClient{})
	basePolicies := readYAML(t, baseDir, teamFile)["policies"]
	require.NotEmpty(t, basePolicies)

	for _, tc := range []struct {
		name       string
		exceptions fleet.GitOpsExceptions
		insecure   bool
	}{
		{"labels", fleet.GitOpsExceptions{Labels: true}, false},
		{"secrets", fleet.GitOpsExceptions{Secrets: true}, false},
		{"secrets with insecure", fleet.GitOpsExceptions{Secrets: true}, true},
		{"software", fleet.GitOpsExceptions{Software: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var flags []string
			if tc.insecure {
				flags = append(flags, "insecure")
			}
			dir, out := generateGitopsInto(t, &MockClient{Exceptions: tc.exceptions}, flags...)

			for typ, keys := range keysByType {
				excepted := isExcepted(tc.exceptions, typ)
				for _, k := range keys {
					_, ok := getValueAtKey(readYAML(t, dir, k[0]), k[1])
					require.Equal(t, !excepted, ok, "%s in %s", k[1], k[0])
				}
				require.Equal(t, excepted, strings.Contains(out, leftOutNote(typ)), out)
			}
			if !tc.insecure {
				require.Equal(t, !tc.exceptions.Secrets, strings.Contains(out, "default.yml: org_settings.secrets"), out)
			}

			// Software files are left out too, and policies still reference the software.
			softwareFiles, err := filepath.Glob(filepath.Join(dir, "lib", "team-a-👍", "*", "my-*"))
			require.NoError(t, err)
			require.Equal(t, !tc.exceptions.Software, len(softwareFiles) > 0, softwareFiles)
			require.Equal(t, basePolicies, readYAML(t, dir, teamFile)["policies"])

			// --key prints the note for a left-out key, and "not found" for a key
			// the file never holds.
			for typ, keys := range keysByType {
				if !isExcepted(tc.exceptions, typ) {
					continue
				}
				for _, k := range keys {
					fleetName, ok := fleetByFile[k[0]]
					if !ok {
						continue
					}
					out := printKey(t, &MockClient{Exceptions: tc.exceptions}, fleetName, k[1])
					require.Contains(t, out, leftOutNote(typ), k)
				}
			}
			require.Contains(t, printKey(t, &MockClient{Exceptions: tc.exceptions}, "", "settings.secrets"), "Key settings.secrets not found in default.yml")
			// A parent key prints its value, plus the note when a key under it was left out.
			for _, k := range [][2]string{{"default.yml", "org_settings"}, {teamFile, "settings"}} {
				out := printKey(t, &MockClient{Exceptions: tc.exceptions}, fleetByFile[k[0]], k[1])
				require.Contains(t, out, "features:", k)
				require.Equal(t, tc.exceptions.Secrets, strings.Contains(out, leftOutNote("secrets")), out)
			}
		})
	}

	t.Run("free", func(t *testing.T) {
		dir, out := generateGitopsInto(t, &MockClient{IsFree: true, Exceptions: fleet.GitOpsExceptions{Labels: true, Secrets: true, Software: true}})
		doc := readYAML(t, dir, "default.yml")
		for _, key := range []string{"labels", "org_settings.secrets"} {
			_, ok := getValueAtKey(doc, key)
			require.True(t, ok, key)
		}
		require.NotContains(t, out, "is excepted from GitOps management")
	})
}

func TestGenerateGitopsPreserveHostActivitiesOnReenrollment(t *testing.T) {
	// Verifies that fleetctl generate-gitops emits
	// activity_expiry_settings.preserve_host_activities_on_reenrollment so
	// existing customers can roundtrip the setting via GitOps.
	fleetClient := &MockClient{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)
	// Sanity-check the source config matches what the generated output should
	// expose.
	require.True(t, appConfig.ActivityExpirySettings.PreserveHostActivitiesOnReenrollment)

	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(&cli.App{}, nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]any),
		AppConfig:    appConfig,
	}

	orgSettingsRaw, err := cmd.generateOrgSettings()
	require.NoError(t, err)

	b, err := yamlMarshalRenamed(orgSettingsRaw)
	require.NoError(t, err)

	var orgSettings map[string]any
	require.NoError(t, yaml.Unmarshal(b, &orgSettings))

	aes, ok := orgSettings["activity_expiry_settings"].(map[string]any)
	require.True(t, ok, "activity_expiry_settings should be present in generated org settings")
	require.Equal(t, true, aes["preserve_host_activities_on_reenrollment"])
}

func TestGenerateOrgSettings(t *testing.T) {
	// Get the test app config.
	fleetClient := &MockClient{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)

	// Create the command.
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(&cli.App{}, nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]interface{}),
		AppConfig:    appConfig,
	}

	// Generate the org settings.
	// Note that nested keys here may be strings,
	// so we'll JSON marshal and unmarshal to a map for comparison.
	orgSettingsRaw, err := cmd.generateOrgSettings()
	require.NoError(t, err)
	require.NotNil(t, orgSettingsRaw)
	var orgSettings map[string]interface{}
	b, err := yamlMarshalRenamed(orgSettingsRaw)
	require.NoError(t, err)
	fmt.Println("Org settings raw:\n", string(b)) // Debugging line
	err = yaml.Unmarshal(b, &orgSettings)
	require.NoError(t, err)

	// Get the expected org settings YAML.
	b, err = os.ReadFile("./testdata/generateGitops/expectedOrgSettings.yaml")
	require.NoError(t, err)
	var expectedAppConfig map[string]interface{}
	err = yaml.Unmarshal(b, &expectedAppConfig)
	require.NoError(t, err)

	// Compare.
	require.Equal(t, expectedAppConfig, orgSettings)

	// An unset mdm.windows_automatic_enrollment must serialize as null rather than an object with an empty default_fleet.
	// Applying null is a no-op; an empty default_fleet would clear whatever default the target server has set.
	appConfig.MDM.WindowsAutomaticEnrollment = optjson.Any[fleet.WindowsAutomaticEnrollment]{}
	orgSettingsRaw, err = cmd.generateOrgSettings()
	require.NoError(t, err)
	b, err = yamlMarshalRenamed(orgSettingsRaw)
	require.NoError(t, err)
	require.NoError(t, yaml.Unmarshal(b, &orgSettings))
	mdmSettings, ok := orgSettings["mdm"].(map[string]any)
	require.True(t, ok)
	we, present := mdmSettings["windows_automatic_enrollment"]
	require.True(t, present, "windows_automatic_enrollment key should still be emitted")
	require.Nil(t, we, "unset windows_automatic_enrollment must serialize as null so applying it is a no-op")
}

// generate-gitops must round-trip the Microsoft Graph credential's identifiers so a generated file can be applied
// back, while never emitting the secret: the API only ever returns the mask.
func TestGenerateOrgSettingsMicrosoftGraphCredentials(t *testing.T) {
	fleetClient := &graphCredClient{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)

	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(&cli.App{}, nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]any),
		AppConfig:    appConfig,
	}

	orgSettingsRaw, err := cmd.generateOrgSettings()
	require.NoError(t, err)
	b, err := yamlMarshalRenamed(orgSettingsRaw)
	require.NoError(t, err)
	var orgSettings map[string]any
	require.NoError(t, yaml.Unmarshal(b, &orgSettings))

	// It belongs under org_settings, alongside certificate_authorities, not under controls: controls are not generated
	// for the global file on Premium, so emitting it there would put it in the Unassigned file where apply ignores it.
	raw, present := orgSettings["microsoft_graph_credentials"]
	require.True(t, present, "microsoft_graph_credentials must be emitted under org_settings")
	creds, ok := raw.([]any)
	require.True(t, ok)
	require.Len(t, creds, 1)
	cred := creds[0].(map[string]any)

	assert.Equal(t, "5b1fc5b6-9502-4cf9-90cf-d0b656eaf7a4", cred["tenant_id"])
	assert.Equal(t, "122349c0-2458-448d-a9ae-f40b81a63213", cred["client_id"])

	secret, ok := cred["client_secret"].(string)
	require.True(t, ok, "client_secret should be a string placeholder")
	assert.Contains(t, secret, "GITOPS_COMMENT", "the secret must be a TODO comment, not a value")
	assert.NotContains(t, secret, fleet.MaskedPassword, "emitting the mask would write it back literally on the next apply")

	var foundWarning bool
	for _, w := range cmd.Messages.SecretWarnings {
		if w.Key == "microsoft_graph_credentials.client_secret" {
			foundWarning = true
			assert.Equal(t, "default.yml", w.Filename, "the credential is global, so the warning names default.yml")
		}
	}
	assert.True(t, foundWarning, "expected a SecretWarning for microsoft_graph_credentials.client_secret")
}

func TestGenerateOrgSettingsAIProvider(t *testing.T) {
	fleetClient := &MockClient{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)
	appConfig.AIProvider = fleet.AIProviderSettings{
		Provider: fleet.AIProviderOpenAI,
		APIKey:   fleet.MaskedPassword,
		LowModel: "gpt-low", HighModel: "gpt-high",
	}

	// The key never comes back from the API, so even --insecure writes a placeholder.
	flagSet := flag.NewFlagSet("test", flag.ContinueOnError)
	flagSet.Bool("insecure", true, "Output sensitive information in plaintext.")
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(&cli.App{}, flagSet, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]any),
		AppConfig:    appConfig,
	}

	orgSettingsRaw, err := cmd.generateOrgSettings()
	require.NoError(t, err)
	b, err := yamlMarshalRenamed(orgSettingsRaw)
	require.NoError(t, err)
	var orgSettings map[string]any
	require.NoError(t, yaml.Unmarshal(b, &orgSettings))

	aiProvider, ok := orgSettings["ai_provider"].(map[string]any)
	require.True(t, ok, "ai_provider must be emitted under org_settings")
	assert.Equal(t, "openai", aiProvider["provider"])
	assert.Equal(t, "gpt-low", aiProvider["low_model"])
	assert.Equal(t, "gpt-high", aiProvider["high_model"])
	key, ok := aiProvider["api_key"].(string)
	require.True(t, ok)
	assert.Contains(t, key, "GITOPS_COMMENT", "the key must be a TODO comment, not a value")
	assert.NotContains(t, key, fleet.MaskedPassword)
	assert.Contains(t, cmd.Messages.SecretWarnings, SecretWarning{Filename: "default.yml", Key: "ai_provider.api_key"})

	// Fleet's AI isn't written out: omitting ai_provider is what selects it.
	appConfig.AIProvider = fleet.AIProviderSettings{}
	orgSettingsRaw, err = cmd.generateOrgSettings()
	require.NoError(t, err)
	assert.NotContains(t, orgSettingsRaw, "ai_provider")
}

func TestGenerateOrgSettingsMaskedGoogleCalendarApiKey(t *testing.T) {
	// This test verifies that generateOrgSettings handles the case where
	// api_key_json is masked (returned as "********" string instead of a map).
	fleetClient := &MockClient{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)

	// Set the Google Calendar API key to masked, which will serialize as "********"
	require.NotEmpty(t, appConfig.Integrations.GoogleCalendar)
	appConfig.Integrations.GoogleCalendar[0].ApiKey.SetMasked()

	// Create the command.
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(&cli.App{}, nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]any),
		AppConfig:    appConfig,
	}

	// Generate the org settings - this should not panic.
	orgSettingsRaw, err := cmd.generateOrgSettings()
	require.NoError(t, err)
	require.NotNil(t, orgSettingsRaw)

	// Verify the result can be marshaled to YAML without error.
	b, err := yamlMarshalRenamed(orgSettingsRaw)
	require.NoError(t, err)

	// Verify api_key_json was replaced with a comment placeholder (not "********")
	var orgSettings map[string]any
	err = yaml.Unmarshal(b, &orgSettings)
	require.NoError(t, err)

	integrations := orgSettings["integrations"].(map[string]any)
	googleCalendar := integrations["google_calendar"].([]any)
	intg := googleCalendar[0].(map[string]any)
	apiKeyJson := intg["api_key_json"]

	// Should be a comment placeholder string, not "********" or a map
	apiKeyJsonStr, ok := apiKeyJson.(string)
	require.True(t, ok, "api_key_json should be a string placeholder")
	require.Contains(t, apiKeyJsonStr, "GITOPS_COMMENT", "api_key_json should be a comment placeholder")

	// Verify SecretWarning was added for google_calendar.api_key_json
	var foundWarning bool
	for _, w := range cmd.Messages.SecretWarnings {
		if w.Key == "integrations.google_calendar.api_key_json" {
			foundWarning = true
			break
		}
	}
	require.True(t, foundWarning, "expected SecretWarning for integrations.google_calendar.api_key_json")
}

func TestGenerateOrgSettingsMaskedGoogleWorkspaceApiKey(t *testing.T) {
	// This test verifies that generateOrgSettings handles the case where the
	// Google Workspace api_key_json is masked (returned as "********" string
	// instead of a map): it must redact the key to a comment placeholder and
	// record a SecretWarning, never emitting the secret.
	fleetClient := &MockClient{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)

	// Set the Google Workspace API key to masked, which will serialize as "********".
	require.NotEmpty(t, appConfig.Integrations.GoogleWorkspace)
	appConfig.Integrations.GoogleWorkspace[0].ApiKey.SetMasked()

	// Create the command.
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(&cli.App{}, nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]any),
		AppConfig:    appConfig,
	}

	// Generate the org settings - this should not panic.
	orgSettingsRaw, err := cmd.generateOrgSettings()
	require.NoError(t, err)
	require.NotNil(t, orgSettingsRaw)

	// Verify the result can be marshaled to YAML without error.
	b, err := yamlMarshalRenamed(orgSettingsRaw)
	require.NoError(t, err)

	// Verify api_key_json was replaced with a comment placeholder (not "********").
	var orgSettings map[string]any
	err = yaml.Unmarshal(b, &orgSettings)
	require.NoError(t, err)

	integrations := orgSettings["integrations"].(map[string]any)
	googleWorkspace := integrations["google_workspace"].([]any)
	intg := googleWorkspace[0].(map[string]any)
	apiKeyJson := intg["api_key_json"]

	// Should be a comment placeholder string, not "********" or a map.
	apiKeyJsonStr, ok := apiKeyJson.(string)
	require.True(t, ok, "api_key_json should be a string placeholder")
	require.Contains(t, apiKeyJsonStr, "GITOPS_COMMENT", "api_key_json should be a comment placeholder")

	// Verify SecretWarning was added for google_workspace.api_key_json.
	var foundWarning bool
	for _, w := range cmd.Messages.SecretWarnings {
		if w.Key == "integrations.google_workspace.api_key_json" {
			foundWarning = true
			break
		}
	}
	require.True(t, foundWarning, "expected SecretWarning for integrations.google_workspace.api_key_json")
}

func TestGenerateOrgSettingsServiceNow(t *testing.T) {
	generate := func(t *testing.T, fleetClient *MockClient, connected bool) (map[string]any, []string) {
		appConfig, err := fleetClient.GetAppConfig()
		require.NoError(t, err)
		require.NotNil(t, appConfig.Integrations.ServiceNow)
		require.Equal(t, fleet.MaskedPassword, appConfig.Integrations.ServiceNow.APIKey)
		if !connected {
			appConfig.Integrations.ServiceNow = nil
		}

		cmd := &GenerateGitopsCommand{
			Client:       fleetClient,
			CLI:          cli.NewContext(&cli.App{}, nil, nil),
			Messages:     Messages{},
			FilesToWrite: make(map[string]any),
			AppConfig:    appConfig,
		}
		orgSettingsRaw, err := cmd.generateOrgSettings()
		require.NoError(t, err)
		b, err := yamlMarshalRenamed(orgSettingsRaw)
		require.NoError(t, err)
		var orgSettings map[string]any
		require.NoError(t, yaml.Unmarshal(b, &orgSettings))

		var warnedKeys []string
		for _, w := range cmd.Messages.SecretWarnings {
			warnedKeys = append(warnedKeys, w.Key)
		}
		return orgSettings["integrations"].(map[string]any), warnedKeys
	}

	t.Run("connected", func(t *testing.T) {
		integrations, warnedKeys := generate(t, &MockClient{}, true)
		serviceNow, ok := integrations["servicenow"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "https://example.service-now.com", serviceNow["url"])
		assert.Contains(t, serviceNow["api_key"], "GITOPS_COMMENT")
		assert.NotContains(t, serviceNow["api_key"], fleet.MaskedPassword)
		assert.Contains(t, warnedKeys, "integrations.servicenow.api_key")
	})

	t.Run("not connected", func(t *testing.T) {
		integrations, warnedKeys := generate(t, &MockClient{}, false)
		serviceNow, present := integrations["servicenow"]
		assert.True(t, present)
		assert.Nil(t, serviceNow)
		assert.NotContains(t, warnedKeys, "integrations.servicenow.api_key")
	})

	t.Run("omitted on free", func(t *testing.T) {
		integrations, warnedKeys := generate(t, &MockClient{IsFree: true}, true)
		assert.NotContains(t, integrations, "servicenow")
		assert.NotContains(t, warnedKeys, "integrations.servicenow.api_key")
	})
}

func TestGeneratedOrgSettingsNoSSO(t *testing.T) {
	// Get the test app config.
	fleetClient := &MockClient{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)

	appConfig.SSOSettings = nil

	// Create the command.
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(&cli.App{}, nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]interface{}),
		AppConfig:    appConfig,
	}

	// Generate the org settings.
	// Note that nested keys here may be strings,
	// so we'll JSON marshal and unmarshal to a map for comparison.
	orgSettingsRaw, err := cmd.generateOrgSettings()
	require.NoError(t, err)
	require.NotNil(t, orgSettingsRaw)
	var orgSettings map[string]any
	b, err := yamlMarshalRenamed(orgSettingsRaw)
	require.NoError(t, err)
	err = yaml.Unmarshal(b, &orgSettings)
	require.NoError(t, err)
}

func TestGenerateSoftwareAutoUpdateSchedule(t *testing.T) {
	configureFMAManifestServer(t)
	fleetClient := &MockClient{}
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(&cli.App{}, nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]any),
		SoftwareList: make(map[uint]Software),
		ScriptList:   make(map[uint]string),
	}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)
	cmd.AppConfig = appConfig

	// prepare FilesToWrite entry like Run() would
	cmd.FilesToWrite["fleets/test.yml"] = map[string]any{}

	// generate software for team 1
	res, err := cmd.generateSoftware("fleets/test.yml", 1, "team-a", false)
	require.NoError(t, err)
	require.NotNil(t, res)

	apps, ok := res["app_store_apps"]
	require.True(t, ok, "expected app_store_apps in result")
	appsList, ok := apps.([]map[string]any)
	if !ok {
		// yaml/unmarshal may produce []interface{}
		rawList, ok := apps.([]any)
		require.True(t, ok, "unexpected app_store_apps type")
		appsList = make([]map[string]any, 0, len(rawList))
		for _, v := range rawList {
			m, ok := v.(map[string]any)
			require.True(t, ok)
			appsList = append(appsList, m)
		}
	}

	var found bool
	for _, a := range appsList {
		if a["app_store_id"] == "9999888877" {
			found = true
			// auto update keys should be present
			val, ok := a["auto_update_enabled"]
			require.True(t, ok)
			assert.Equal(t, true, val)

			start, ok := a["auto_update_window_start"]
			require.True(t, ok)
			assert.Equal(t, "01:00", start)

			end, ok := a["auto_update_window_end"]
			require.True(t, ok)
			assert.Equal(t, "03:00", end)
		}
	}
	require.True(t, found, "did not find iOS auto-update app in generated software")
}

func TestGeneratedOrgSettingsOktaConditionalAccessNotIncluded(t *testing.T) {
	// Get the test app config.
	fleetClient := &MockClient{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)

	// Set Okta conditional access fields (these should NOT appear in GitOps output)
	appConfig.ConditionalAccess = &fleet.ConditionalAccessSettings{
		MicrosoftEntraTenantID:             "test-tenant-id",
		MicrosoftEntraConnectionConfigured: true,
		OktaIDPID:                          optjson.SetString("https://okta.example.com/idp"),
		OktaAssertionConsumerServiceURL:    optjson.SetString("https://okta.example.com/acs"),
		OktaAudienceURI:                    optjson.SetString("https://okta.example.com/audience"),
		OktaCertificate:                    optjson.SetString("-----BEGIN CERTIFICATE-----\ntest\n-----END CERTIFICATE-----"),
	}

	// Create the command.
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(&cli.App{}, nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]interface{}),
		AppConfig:    appConfig,
	}

	// Generate the org settings.
	orgSettingsRaw, err := cmd.generateOrgSettings()
	require.NoError(t, err)
	require.NotNil(t, orgSettingsRaw)
	var orgSettings map[string]any
	b, err := yamlMarshalRenamed(orgSettingsRaw)
	require.NoError(t, err)
	err = yaml.Unmarshal(b, &orgSettings)
	require.NoError(t, err)

	// Verify that conditional_access section does not exist in the output
	// (Okta configs are not supported in GitOps)
	_, hasConditionalAccess := orgSettings["conditional_access"]
	assert.False(t, hasConditionalAccess, "conditional_access section should not be present in GitOps output as Okta configs are not supported")

	// Also verify by checking the YAML string directly
	yamlStr := string(b)
	assert.NotContains(t, yamlStr, "okta_idp_id", "Okta IDP ID should not be in GitOps output")
	assert.NotContains(t, yamlStr, "okta_assertion_consumer_service_url", "Okta ACS URL should not be in GitOps output")
	assert.NotContains(t, yamlStr, "okta_audience_uri", "Okta Audience URI should not be in GitOps output")
	assert.NotContains(t, yamlStr, "okta_certificate", "Okta Certificate should not be in GitOps output")
	assert.NotContains(t, yamlStr, "microsoft_entra_tenant_id", "Microsoft Entra Tenant ID should not be in GitOps output")
	assert.NotContains(t, yamlStr, "microsoft_entra_connection_configured", "Microsoft Entra connection status should not be in GitOps output")
}

func TestGenerateOrgSettingsInsecure(t *testing.T) {
	// Get the test app config.
	fleetClient := &MockClient{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)

	flagSet := flag.NewFlagSet("test", flag.ContinueOnError)
	flagSet.Bool("insecure", true, "Output sensitive information in plaintext.")
	// Create the command.
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(&cli.App{}, flagSet, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]interface{}),
		AppConfig:    appConfig,
	}

	// Generate the org settings.
	// Note that nested keys here may be strings,
	// so we'll JSON marshal and unmarshal to a map for comparison.
	orgSettingsRaw, err := cmd.generateOrgSettings()
	require.NoError(t, err)
	require.NotNil(t, orgSettingsRaw)
	var orgSettings map[string]interface{}
	b, err := yamlMarshalRenamed(orgSettingsRaw)
	require.NoError(t, err)
	fmt.Println("Org settings raw:\n", string(b)) // Debugging line
	err = yaml.Unmarshal(b, &orgSettings)
	require.NoError(t, err)

	// Get the expected org settings YAML.
	b, err = os.ReadFile("./testdata/generateGitops/expectedOrgSettings-insecure.yaml")
	require.NoError(t, err)
	var expectedAppConfig map[string]interface{}
	err = yaml.Unmarshal(b, &expectedAppConfig)
	require.NoError(t, err)

	// Compare.
	require.Equal(t, expectedAppConfig, orgSettings)

	// GET /config masks these integration secrets, so insecure mode must still warn instead of exporting the mask.
	var warnedKeys []string
	for _, w := range cmd.Messages.SecretWarnings {
		warnedKeys = append(warnedKeys, w.Key)
	}
	for _, key := range []string{
		"integrations.google_calendar.api_key_json",
		"integrations.jira.api_token",
		"integrations.zendesk.api_token",
		"integrations.google_workspace.api_key_json",
		"integrations.servicenow.api_key",
	} {
		assert.Contains(t, warnedKeys, key)
	}
}

func TestGenerateTeamSettings(t *testing.T) {
	// Get the test team.
	fleetClient := &MockClient{}
	team, err := fleetClient.GetTeam(1)
	require.NoError(t, err)

	// Create the command.
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(&cli.App{}, nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]interface{}),
		AppConfig:    nil,
	}

	// Generate the org settings.
	// Note that nested keys here may be strings,
	// so we'll JSON marshal and unmarshal to a map for comparison.
	TeamSettingsRaw, err := cmd.generateTeamSettings("team.yml", team)
	require.NoError(t, err)
	require.NotNil(t, TeamSettingsRaw)
	var TeamSettings map[string]interface{}
	b, err := yamlMarshalRenamed(TeamSettingsRaw)
	require.NoError(t, err)
	fmt.Println("Team settings raw:\n", string(b)) // Debugging line
	err = yaml.Unmarshal(b, &TeamSettings)
	require.NoError(t, err)

	// Get the expected org settings YAML.
	b, err = os.ReadFile("./testdata/generateGitops/expectedTeamSettings.yaml")
	require.NoError(t, err)
	var expectedAppConfig map[string]interface{}
	err = yaml.Unmarshal(b, &expectedAppConfig)
	require.NoError(t, err)

	// Compare.
	require.Equal(t, expectedAppConfig, TeamSettings)
}

func TestGenerateTeamSettingsInsecure(t *testing.T) {
	// Get the test team.
	fleetClient := &MockClient{}
	team, err := fleetClient.GetTeam(1)
	require.NoError(t, err)

	flagSet := flag.NewFlagSet("test", flag.ContinueOnError)
	flagSet.Bool("insecure", true, "Output sensitive information in plaintext.")
	// Create the command.
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(&cli.App{}, flagSet, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]interface{}),
		AppConfig:    nil,
	}

	// Generate the org settings.
	// Note that nested keys here may be strings,
	// so we'll JSON marshal and unmarshal to a map for comparison.
	TeamSettingsRaw, err := cmd.generateTeamSettings("team.yml", team)
	require.NoError(t, err)
	require.NotNil(t, TeamSettingsRaw)
	var TeamSettings map[string]interface{}
	b, err := yamlMarshalRenamed(TeamSettingsRaw)
	require.NoError(t, err)
	fmt.Println("Team settings raw:\n", string(b)) // Debugging line
	err = yaml.Unmarshal(b, &TeamSettings)
	require.NoError(t, err)

	// Get the expected org settings YAML.
	b, err = os.ReadFile("./testdata/generateGitops/expectedTeamSettings-insecure.yaml")
	require.NoError(t, err)
	var expectedAppConfig map[string]interface{}
	err = yaml.Unmarshal(b, &expectedAppConfig)
	require.NoError(t, err)

	// Compare.
	require.Equal(t, expectedAppConfig, TeamSettings)
}

// For the purpose of testing macos_setup generation,
// Team 1 has setup experience software with InstallDuringSetup enabled,
// Team 2 has setup experience software with InstallDuringSetup disabled,
// Team 3 has a bootstrap package,
// Team 4 has a setup experience script,
// Team 5 has an Apple MDM enrollment profile.
func TestGenerateControls(t *testing.T) {
	// Get the test app config.
	fleetClient := &MockClient{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)

	// Create the command.
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(cli.NewApp(), nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]interface{}),
		AppConfig:    appConfig,
		ScriptList:   make(map[uint]string),
	}

	// Generate global controls.
	// Note that nested keys here may be strings,
	// so we'll JSON marshal and unmarshal to a map for comparison.
	mdmConfig := fleet.TeamMDM{
		EnableDiskEncryption: appConfig.MDM.EnableDiskEncryption.Value,
		MacOSUpdates:         appConfig.MDM.MacOSUpdates,
		IOSUpdates:           appConfig.MDM.IOSUpdates,
		IPadOSUpdates:        appConfig.MDM.IPadOSUpdates,
		WindowsUpdates:       appConfig.MDM.WindowsUpdates,
		MacOSSetup:           appConfig.MDM.MacOSSetup,
	}
	controlsRaw, err := cmd.generateControls(nil, "", &mdmConfig)
	require.NoError(t, err)
	require.NotNil(t, controlsRaw)
	var controls map[string]interface{}
	b, err := yaml.Marshal(controlsRaw)
	require.NoError(t, err)
	fmt.Println("Controls raw:\n", string(b)) // Debugging line
	err = yaml.Unmarshal(b, &controls)
	require.NoError(t, err)

	// Get the expected org settings YAML.
	b, err = os.ReadFile("./testdata/generateGitops/expectedGlobalControls.yaml")
	require.NoError(t, err)
	var expectedControls map[string]interface{}
	err = yaml.Unmarshal(b, &expectedControls)
	require.NoError(t, err)

	// Compare.
	require.Equal(t, expectedControls, controls)

	if fileContents, ok := cmd.FilesToWrite["lib/profiles/global-macos-mobileconfig-profile.mobileconfig"]; ok {
		require.Equal(t, "<xml>global macos mobileconfig profile</xml>", fileContents)
	} else {
		t.Fatalf("Expected file not found")
	}

	if fileContents, ok := cmd.FilesToWrite["lib/profiles/global-macos-json-profile.json"]; ok {
		require.Equal(t, `{"profile": "global macos json profile"}`, fileContents)
	} else {
		t.Fatalf("Expected file not found")
	}

	if fileContents, ok := cmd.FilesToWrite["lib/profiles/global-windows-profile.xml"]; ok {
		require.Equal(t, "<xml>global windows profile</xml>", fileContents)
	} else {
		t.Fatalf("Expected file not found")
	}

	if fileContents, ok := cmd.FilesToWrite["lib/profiles/global-android-profile.json"]; ok {
		require.Equal(t, `{"name": "Global Android Profile", "cameraDisabled": true}`, fileContents)
	} else {
		t.Fatalf("Expected file not found")
	}

	// Generate controls for no-team, sending in an MDM config with "EndUserAuthentication" disabled.
	// Mocks for no team don't return any scripts, bootstrap, software, or profiles,
	// so it should _not_ generate a macos_setup config.
	mdmConfig = fleet.TeamMDM{
		MacOSSetup: fleet.MacOSSetup{
			EnableEndUserAuthentication: false,
		},
	}
	controlsRaw, err = cmd.generateControls(ptr.Uint(0), "no_team", &mdmConfig)
	require.NoError(t, err)
	// Check that the controls do not contain a setup_experience section
	_, ok := controlsRaw["setup_experience"]
	require.False(t, ok, "Expected no setup_experience section for no-team controls")

	// Try that again, but with an MDM config that has "EndUserAuthentication" enabled.
	mdmConfig = fleet.TeamMDM{
		MacOSSetup: fleet.MacOSSetup{
			EnableEndUserAuthentication: true,
		},
	}
	controlsRaw, err = cmd.generateControls(ptr.Uint(0), "no_team", &mdmConfig)
	require.NoError(t, err)
	// Check that the controls do contain a macos_setup section
	verifyControlsHasMacosSetup(t, controlsRaw)

	// The Windows managed local account alone needs the placeholder too, also with only Windows MDM on.
	mdmConfig = fleet.TeamMDM{
		MacOSSetup: fleet.MacOSSetup{
			EnableManagedLocalAccountWindows: optjson.SetBool(true),
		},
	}
	for _, appleMDM := range []bool{true, false} {
		cmd.AppConfig.MDM.EnabledAndConfigured = appleMDM
		controlsRaw, err = cmd.generateControls(new(uint(0)), "no_team", &mdmConfig)
		require.NoError(t, err)
		verifyControlsHasMacosSetup(t, controlsRaw)
		controlsYaml, err := yamlMarshalRenamed(controlsRaw)
		require.NoError(t, err)
		require.NotContains(t, string(controlsYaml), "enable_managed_local_account")
	}
	cmd.AppConfig.MDM.EnabledAndConfigured = true

	b, err = os.ReadFile("./testdata/generateGitops/teamConfig.json")
	require.NoError(t, err)
	var teamConfig fleet.TeamConfig
	require.NoError(t, json.Unmarshal(b, &teamConfig))
	mdmConfig = teamConfig.MDM

	// Generate controls for a team.
	// Note that nested keys here may be strings,
	// so we'll JSON marshal and unmarshal to a map for comparison.
	controlsRaw, err = cmd.generateControls(new(uint(1)), "some_team", &mdmConfig)
	require.NoError(t, err)
	require.NotNil(t, controlsRaw)
	b, err = yaml.Marshal(controlsRaw)
	require.NoError(t, err)
	fmt.Println("Controls raw:\n", string(b)) // Debugging line
	// Decode into fresh maps: unmarshaling into the maps used for the global
	// comparison above would merge the two results instead of replacing.
	controls = nil
	err = yaml.Unmarshal(b, &controls)
	require.NoError(t, err)

	// Get the expected controls YAML.
	b, err = os.ReadFile("./testdata/generateGitops/expectedTeamControls.yaml")
	require.NoError(t, err)
	expectedControls = nil
	err = yaml.Unmarshal(b, &expectedControls)
	require.NoError(t, err)

	if fileContents, ok := cmd.FilesToWrite["lib/some_team/profiles/team-macos-mobileconfig-profile.mobileconfig"]; ok {
		require.Equal(t, "<xml>test mobileconfig profile</xml>", fileContents)
	} else {
		t.Fatalf("Expected file not found")
	}

	if fileContents, ok := cmd.FilesToWrite["lib/some_team/scripts/Script B.ps1"]; ok {
		require.Equal(t, "pop goes the weasel!", fileContents)
	} else {
		t.Fatalf("Expected file not found")
	}

	// Compare.
	require.Equal(t, expectedControls, controls)

	// Generate controls for a team with software but none that installs during setup.
	controlsRaw, err = cmd.generateControls(ptr.Uint(2), "some_team", nil)
	require.NoError(t, err)
	require.NotNil(t, controlsRaw)
	_, ok = controlsRaw["setup_experience"]
	require.False(t, ok, "Expected no setup_experience section")

	// Generate controls for a team with a bootstrap pacakge.
	controlsRaw, err = cmd.generateControls(ptr.Uint(3), "some_team", nil)
	require.NoError(t, err)
	verifyControlsHasMacosSetup(t, controlsRaw)

	// Generate controls for a team with a setup experience script.
	controlsRaw, err = cmd.generateControls(ptr.Uint(4), "some_team", nil)
	require.NoError(t, err)
	verifyControlsHasMacosSetup(t, controlsRaw)

	// Generate controls for a team with a setup experience profile.
	controlsRaw, err = cmd.generateControls(ptr.Uint(5), "some_team", nil)
	require.NoError(t, err)
	verifyControlsHasMacosSetup(t, controlsRaw)
}

func TestGenerateGitopsAppleAccountProvisioning(t *testing.T) {
	fleetClient := &MockClient{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)
	appConfig.MDM.AppleAccountProvisioning = fleet.AppleAccountProvisioning{
		OAuthIdPTokenURL: optjson.SetString("https://idp.example.com/oauth2/v1/token"),
		OAuthIdPClientID: optjson.SetString("client-id"),
	}

	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(&cli.App{}, nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]any),
		AppConfig:    appConfig,
	}

	controls, err := cmd.generateControls(nil, "", &fleet.TeamMDM{})
	require.NoError(t, err)

	aap, ok := controls["apple_account_provisioning"].(map[string]any)
	require.True(t, ok, "apple_account_provisioning should be emitted for global controls")
	require.Equal(t, "https://idp.example.com/oauth2/v1/token", aap["oauth_idp_token_url"])
	require.Equal(t, "client-id", aap["oauth_idp_client_id"])

	// The secret is masked/non-exportable, so it's emitted as a TODO comment
	// registered against default.yml rather than the real value.
	secretToken, ok := aap["oauth_idp_client_secret"].(string)
	require.True(t, ok)
	var found bool
	for _, c := range cmd.Comments {
		if c.Token == secretToken {
			require.Equal(t, "default.yml", c.Filename)
			require.Contains(t, c.Comment, "TODO")
			found = true
		}
	}
	require.True(t, found, "the client secret should be emitted as a registered TODO comment")
}

func TestGenerateSoftware(t *testing.T) {
	configureFMAManifestServer(t)
	// Get the test app config.
	fleetClient := &MockClient{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)

	// Create the command.
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(cli.NewApp(), nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]interface{}),
		AppConfig:    appConfig,
		SoftwareList: make(map[uint]Software),
	}

	softwareRaw, err := cmd.generateSoftware("team.yml", 1, "some-team", false)
	require.NoError(t, err)
	require.NotNil(t, softwareRaw)
	var software map[string]any
	b, err := yaml.Marshal(softwareRaw)
	require.NoError(t, err)
	fmt.Println("software raw:\n", string(b)) // Debugging line
	err = yaml.Unmarshal(b, &software)
	require.NoError(t, err)

	// Get the expected org settings YAML.
	b, err = os.ReadFile("./testdata/generateGitops/expectedTeamSoftware.yaml")
	require.NoError(t, err)
	var expectedSoftware map[string]any
	err = yaml.Unmarshal(b, &expectedSoftware)
	require.NoError(t, err)

	// Compare.
	require.Equal(t, expectedSoftware, software)

	if fileContents, ok := cmd.FilesToWrite["lib/some-team/scripts/my-software-package-darwin-install.sh"]; ok {
		require.Equal(t, "foo", fileContents)
	} else {
		t.Fatalf("Expected file not found")
	}

	if fileContents, ok := cmd.FilesToWrite["lib/some-team/scripts/my-software-package-darwin-postinstall.sh"]; ok {
		require.Equal(t, "bar", fileContents)
	} else {
		t.Fatalf("Expected file not found")
	}

	if fileContents, ok := cmd.FilesToWrite["lib/some-team/scripts/my-software-package-darwin-uninstall.sh"]; ok {
		require.Equal(t, "baz", fileContents)
	} else {
		t.Fatalf("Expected file not found")
	}

	if fileContents, ok := cmd.FilesToWrite["lib/some-team/queries/my-software-package-darwin-preinstallquery.yml"]; ok {
		require.Equal(t, []map[string]any{{
			"query": "SELECT * FROM pre_install_query",
		}}, fileContents)
	} else {
		t.Fatalf("Expected file not found")
	}

	if fileContents, ok := cmd.FilesToWrite["lib/some-team/scripts/my-fma-darwin-postinstall.sh"]; ok {
		require.Equal(t, "postinstall", fileContents)
	} else {
		t.Fatalf("Expected file not found")
	}

	if fileContents, ok := cmd.FilesToWrite["lib/some-team/queries/my-fma-darwin-preinstallquery.yml"]; ok {
		require.Equal(t, []map[string]any{{
			"query": "SELECT * FROM pre_install_query",
		}}, fileContents)
	} else {
		t.Fatalf("Expected file not found")
	}

	// The windows FMA is patch_when_closed, so its query is not written out.
	require.NotContains(t, cmd.FilesToWrite, "lib/some-team/queries/my-windows-fma-windows-preinstallquery.yml")

	// The notify FMA is notify_before_patching, so its query is not written out either.
	require.NotContains(t, cmd.FilesToWrite, "lib/some-team/queries/my-notify-fma-darwin-preinstallquery.yml")

	// Same for the patch_deadline FMA.
	require.NotContains(t, cmd.FilesToWrite, "lib/some-team/queries/my-deadline-fma-darwin-preinstallquery.yml")

	if fileContents, ok := cmd.FilesToWrite["lib/some-team/software/my-setup-experience-app-android-config.json"]; ok {
		require.JSONEq(t, `{"managedConfiguration": "WORK_PROFILE_ALLOWED"}`, string(fileContents.([]byte)))
	} else {
		t.Fatalf("Expected android configuration file not found")
	}

	if fileContents, ok := cmd.FilesToWrite["lib/some-team/software/my-ios-auto-update-app-ios-config.xml"]; ok {
		require.Equal(t, []byte(`<dict><key>foo</key><string>bar</string></dict>`), fileContents)
	} else {
		t.Fatalf("Expected iOS configuration file not found")
	}

	// Each version of the multi-version app writes its own configuration file.
	if fileContents, ok := cmd.FilesToWrite["lib/some-team/software/my-multi-version-app-ios-production-config.xml"]; ok {
		require.Equal(t, []byte(`<dict><key>env</key><string>production</string></dict>`), fileContents)
	} else {
		t.Fatalf("Expected Production version configuration file not found")
	}

	if fileContents, ok := cmd.FilesToWrite["lib/some-team/software/my-multi-version-app-ios-test-config.xml"]; ok {
		require.Equal(t, []byte(`<dict><key>env</key><string>test</string></dict>`), fileContents)
	} else {
		t.Fatalf("Expected Test version configuration file not found")
	}

	// Microsoft Store scripts are written as stored, with their variables in place.
	for name, contents := range map[string]any{
		"lib/some-team/scripts/my-windows-store-app-windows-9nblggh4nns1-install.ps1":                    "winget install --id $MICROSOFT_STORE_ID",
		"lib/some-team/scripts/my-windows-store-app-windows-9nblggh4nns1-postinstall.ps1":                "Get-AppxPackage $PACKAGE_ID",
		"lib/some-team/queries/my-windows-store-app-windows-9nblggh4nns1-preinstallquery.yml":            []map[string]any{{"query": "SELECT 1 FROM os_version WHERE platform = 'windows';"}},
		"lib/some-team/scripts/my-windows-store-versions-windows-9wzdncrfj3tj-pilot-install.ps1":         "pilot install $MICROSOFT_STORE_ID",
		"lib/some-team/scripts/my-windows-store-versions-windows-9wzdncrfj3tj-pilot-uninstall.ps1":       "pilot uninstall $PACKAGE_ID",
		"lib/some-team/scripts/my-windows-store-versions-windows-9wzdncrfj3tj-pilot-postinstall.ps1":     "pilot postinstall",
		"lib/some-team/queries/my-windows-store-versions-windows-9wzdncrfj3tj-pilot-preinstallquery.yml": []map[string]any{{"query": "SELECT 1 FROM pilot;"}},
	} {
		require.Contains(t, cmd.FilesToWrite, name)
		require.Equal(t, contents, cmd.FilesToWrite[name], name)
	}
	// Default scripts and empty fields write no files.
	for name := range cmd.FilesToWrite {
		require.NotContains(t, name, "my-windows-store-versions-windows-9wzdncrfj3tj-broad")
	}
	require.NotContains(t, cmd.FilesToWrite, "lib/some-team/scripts/my-windows-store-app-windows-9nblggh4nns1-uninstall.ps1")
}

// TestGenerateSoftwareScriptPackages tests that script packages (.sh and .ps1)
// do not output install_script, post_install_script, uninstall_script, or
// pre_install_query fields in GitOps YAML, even though these fields may be
// populated internally (the file contents become the install script).
func TestGenerateSoftwareScriptPackages(t *testing.T) {
	fleetClient := &MockClientWithScriptPackage{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)

	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(cli.NewApp(), nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]interface{}),
		AppConfig:    appConfig,
		SoftwareList: make(map[uint]Software),
	}

	softwareRaw, err := cmd.generateSoftware("team.yml", 2, "script-team", false)
	require.NoError(t, err)
	require.NotNil(t, softwareRaw)

	var software map[string]interface{}
	b, err := yaml.Marshal(softwareRaw)
	require.NoError(t, err)
	fmt.Println("software with script packages:\n", string(b))

	err = yaml.Unmarshal(b, &software)
	require.NoError(t, err)

	packages, ok := software["packages"].([]interface{})
	require.True(t, ok, "packages should be an array")
	require.Len(t, packages, 4, "should have 4 packages: 1 regular + 3 scripts (.sh, .ps1, and .py)")

	// Identify by URL since hash_sha256 includes comment tokens
	var shScriptPkg, ps1ScriptPkg, pyScriptPkg, regularPkg map[string]any
	for _, pkg := range packages {
		p := pkg.(map[string]interface{})
		url, ok := p["url"].(string)
		if !ok {
			continue
		}
		switch url {
		case "https://example.com/download/my-script.sh":
			shScriptPkg = p
		case "https://example.com/download/setup.ps1":
			ps1ScriptPkg = p
		case "https://example.com/download/install.py":
			pyScriptPkg = p
		case "https://example.com/download/regular-package.deb":
			regularPkg = p
		}
	}

	require.NotNil(t, shScriptPkg, ".sh script package should exist")
	require.NotNil(t, ps1ScriptPkg, ".ps1 script package should exist")
	require.NotNil(t, pyScriptPkg, ".py script package should exist")
	require.NotNil(t, regularPkg, "regular package should exist")

	_, hasInstallScript := shScriptPkg["install_script"]
	require.False(t, hasInstallScript, ".sh script package should NOT have install_script in YAML output")

	_, hasPostInstallScript := shScriptPkg["post_install_script"]
	require.False(t, hasPostInstallScript, ".sh script package should NOT have post_install_script in YAML output")

	_, hasUninstallScript := shScriptPkg["uninstall_script"]
	require.False(t, hasUninstallScript, ".sh script package should NOT have uninstall_script in YAML output")

	_, hasPreInstallQuery := shScriptPkg["pre_install_query"]
	require.False(t, hasPreInstallQuery, ".sh script package should NOT have pre_install_query in YAML output")

	_, hasInstallScript = ps1ScriptPkg["install_script"]
	require.False(t, hasInstallScript, ".ps1 script package should NOT have install_script in YAML output")

	_, hasPostInstallScript = ps1ScriptPkg["post_install_script"]
	require.False(t, hasPostInstallScript, ".ps1 script package should NOT have post_install_script in YAML output")

	_, hasUninstallScript = ps1ScriptPkg["uninstall_script"]
	require.False(t, hasUninstallScript, ".ps1 script package should NOT have uninstall_script in YAML output")

	_, hasPreInstallQuery = ps1ScriptPkg["pre_install_query"]
	require.False(t, hasPreInstallQuery, ".ps1 script package should NOT have pre_install_query in YAML output")

	_, hasInstallScript = pyScriptPkg["install_script"]
	require.False(t, hasInstallScript, ".py script package should NOT have install_script in YAML output")

	_, hasPostInstallScript = pyScriptPkg["post_install_script"]
	require.False(t, hasPostInstallScript, ".py script package should NOT have post_install_script in YAML output")

	_, hasUninstallScript = pyScriptPkg["uninstall_script"]
	require.False(t, hasUninstallScript, ".py script package should NOT have uninstall_script in YAML output")

	_, hasPreInstallQuery = pyScriptPkg["pre_install_query"]
	require.False(t, hasPreInstallQuery, ".py script package should NOT have pre_install_query in YAML output")

	require.Contains(t, shScriptPkg, "url", ".sh script package should have url")
	require.Contains(t, shScriptPkg, "hash_sha256", ".sh script package should have hash_sha256")
	require.Contains(t, ps1ScriptPkg, "url", ".ps1 script package should have url")
	require.Contains(t, ps1ScriptPkg, "hash_sha256", ".ps1 script package should have hash_sha256")
	require.Contains(t, pyScriptPkg, "url", ".py script package should have url")
	require.Contains(t, pyScriptPkg, "hash_sha256", ".py script package should have hash_sha256")

	require.Contains(t, regularPkg, "install_script", "regular package should have install_script")
	require.Contains(t, regularPkg, "post_install_script", "regular package should have post_install_script")
	require.Contains(t, regularPkg, "uninstall_script", "regular package should have uninstall_script")
	require.Contains(t, regularPkg, "pre_install_query", "regular package should have pre_install_query")

	// Only the regular package keeps a version in its generated comment.
	commentFor := func(name string) string {
		for _, c := range cmd.Comments {
			if strings.Contains(c.Comment, name) {
				return c.Comment
			}
		}
		return ""
	}
	require.NotContains(t, commentFor("my-script.sh"), "version", ".sh script package comment should not mention version")
	require.NotContains(t, commentFor("setup.ps1"), "version", ".ps1 script package comment should not mention version")
	require.NotContains(t, commentFor("install.py"), "version", ".py script package comment should not mention version")
	require.Contains(t, commentFor("regular-package.deb"), "version", "regular package comment should still mention version")

	for filename := range cmd.FilesToWrite {
		require.NotContains(t, filename, "my-script-linux-install", "should not write install script file for .sh script package")
		require.NotContains(t, filename, "my-script-linux-postinstall", "should not write post-install script file for .sh script package")
		require.NotContains(t, filename, "my-script-linux-uninstall", "should not write uninstall script file for .sh script package")
		require.NotContains(t, filename, "my-script-linux-preinstallquery", "should not write pre-install query file for .sh script package")

		require.NotContains(t, filename, "powershell-script-windows-install", "should not write install script file for .ps1 script package")
		require.NotContains(t, filename, "powershell-script-windows-postinstall", "should not write post-install script file for .ps1 script package")
		require.NotContains(t, filename, "powershell-script-windows-uninstall", "should not write uninstall script file for .ps1 script package")
		require.NotContains(t, filename, "powershell-script-windows-preinstallquery", "should not write pre-install query file for .ps1 script package")

		require.NotContains(t, filename, "python-script-linux-install", "should not write install script file for .py script package")
		require.NotContains(t, filename, "python-script-linux-postinstall", "should not write post-install script file for .py script package")
		require.NotContains(t, filename, "python-script-linux-uninstall", "should not write uninstall script file for .py script package")
		require.NotContains(t, filename, "python-script-linux-preinstallquery", "should not write pre-install query file for .py script package")
	}
}

type MockClientWithScriptPackage struct {
	MockClient
}

func (c *MockClientWithScriptPackage) ListSoftwareTitles(query string) ([]fleet.SoftwareTitleListResult, error) {
	switch query {
	case "available_for_install=1&fleet_id=2&order_key=name":
		return []fleet.SoftwareTitleListResult{
			{
				ID:         3,
				Name:       "My Script",
				HashSHA256: ptr.String("script-package-hash"),
				Packages: []fleet.SoftwarePackageListItem{{
					Name:     "my-script.sh",
					Platform: "linux",
					Version:  "1.0",
				}},
			},
			{
				ID:         4,
				Name:       "Regular Package",
				HashSHA256: ptr.String("regular-package-hash"),
				Packages: []fleet.SoftwarePackageListItem{{
					Name:     "regular-package.deb",
					Platform: "linux",
					Version:  "2.0",
				}},
			},
			{
				ID:         5,
				Name:       "PowerShell Script",
				HashSHA256: ptr.String("ps1-script-hash"),
				Packages: []fleet.SoftwarePackageListItem{{
					Name:     "setup.ps1",
					Platform: "windows",
					Version:  "1.5",
				}},
			},
			{
				ID:         6,
				Name:       "Python Script",
				HashSHA256: new("py-script-hash"),
				Packages: []fleet.SoftwarePackageListItem{{
					Name:     "install.py",
					Platform: "linux",
					Version:  "1.2",
				}},
			},
		}, nil
	default:
		return c.MockClient.ListSoftwareTitles(query)
	}
}

func (c *MockClientWithScriptPackage) GetSoftwareTitleByID(id uint, teamID *uint) (*fleet.SoftwareTitle, error) {
	switch id {
	case 3:
		if *teamID != 2 {
			return nil, errors.New("team ID mismatch")
		}
		// InstallScript is populated internally from file contents, but these fields
		// should NOT be output in GitOps YAML
		return &fleet.SoftwareTitle{
			ID: 3,
			Packages: []fleet.SoftwareInstaller{{
				InstallScript:     "#!/bin/bash\necho 'This is the script content'",
				PostInstallScript: "",
				UninstallScript:   "",
				PreInstallQuery:   "",
				SelfService:       true,
				Platform:          "linux",
				URL:               "https://example.com/download/my-script.sh",
				Name:              "my-script.sh",
			}},
		}, nil
	case 4:
		if *teamID != 2 {
			return nil, errors.New("team ID mismatch")
		}
		return &fleet.SoftwareTitle{
			ID: 4,
			Packages: []fleet.SoftwareInstaller{{
				InstallScript:     "install script content",
				PostInstallScript: "post-install script content",
				UninstallScript:   "uninstall script content",
				PreInstallQuery:   "SELECT 1",
				SelfService:       false,
				Platform:          "linux",
				URL:               "https://example.com/download/regular-package.deb",
				Name:              "regular-package.deb",
			}},
		}, nil
	case 5:
		if *teamID != 2 {
			return nil, errors.New("team ID mismatch")
		}
		// InstallScript is populated internally from file contents, but these fields
		// should NOT be output in GitOps YAML
		return &fleet.SoftwareTitle{
			ID: 5,
			Packages: []fleet.SoftwareInstaller{{
				InstallScript:     "Write-Host 'This is the PowerShell script content'",
				PostInstallScript: "",
				UninstallScript:   "",
				PreInstallQuery:   "",
				SelfService:       true,
				Platform:          "windows",
				URL:               "https://example.com/download/setup.ps1",
				Name:              "setup.ps1",
			}},
		}, nil
	case 6:
		if *teamID != 2 {
			return nil, errors.New("team ID mismatch")
		}
		// InstallScript is populated internally from file contents, but these fields
		// should NOT be output in GitOps YAML
		return &fleet.SoftwareTitle{
			ID: 6,
			Packages: []fleet.SoftwareInstaller{{
				InstallScript:     "#!/usr/bin/env python3\nprint('This is the Python script content')",
				PostInstallScript: "",
				UninstallScript:   "",
				PreInstallQuery:   "",
				SelfService:       true,
				Platform:          "linux",
				URL:               "https://example.com/download/install.py",
				Name:              "install.py",
			}},
		}, nil
	default:
		return c.MockClient.GetSoftwareTitleByID(id, teamID)
	}
}

func (c *MockClientWithScriptPackage) GetSetupExperienceSoftware(platform string, teamID uint) ([]fleet.SoftwareTitleListResult, error) {
	if teamID == 2 {
		return []fleet.SoftwareTitleListResult{}, nil
	}
	return c.MockClient.GetSetupExperienceSoftware(platform, teamID)
}

type MockClientPlatformPackages struct {
	MockClient
}

func (c *MockClientPlatformPackages) ListSoftwareTitles(query string) ([]fleet.SoftwareTitleListResult, error) {
	if query == "available_for_install=1&fleet_id=2&order_key=name" {
		return []fleet.SoftwareTitleListResult{
			{
				ID:         8,
				Name:       "Linux Package",
				HashSHA256: new("linux-package-hash"),
				Packages: []fleet.SoftwarePackageListItem{{
					Name:     "linux-package.deb",
					Platform: "linux",
					Version:  "1.0",
				}},
			},
			{
				ID:         9,
				Name:       "Windows Package",
				HashSHA256: new("windows-package-hash"),
				Packages: []fleet.SoftwarePackageListItem{{
					Name:     "windows-package.msi",
					Platform: "windows",
					Version:  "2.0",
				}},
			},
		}, nil
	}
	return c.MockClient.ListSoftwareTitles(query)
}

func (c *MockClientPlatformPackages) GetSoftwareTitleByID(id uint, teamID *uint) (*fleet.SoftwareTitle, error) {
	switch id {
	case 8:
		return &fleet.SoftwareTitle{
			ID: 8,
			Packages: []fleet.SoftwareInstaller{{
				InstallScript:     "linux install",
				PostInstallScript: "linux post-install",
				UninstallScript:   "linux uninstall",
				Platform:          "linux",
				Name:              "linux-package.deb",
			}},
		}, nil
	case 9:
		return &fleet.SoftwareTitle{
			ID: 9,
			Packages: []fleet.SoftwareInstaller{{
				InstallScript:     "windows install",
				PostInstallScript: "windows post-install",
				UninstallScript:   "windows uninstall",
				Platform:          "windows",
				Name:              "windows-package.msi",
			}},
		}, nil
	default:
		return c.MockClient.GetSoftwareTitleByID(id, teamID)
	}
}

func (c *MockClientPlatformPackages) GetSetupExperienceSoftware(platform string, teamID uint) ([]fleet.SoftwareTitleListResult, error) {
	if teamID == 2 {
		return []fleet.SoftwareTitleListResult{}, nil
	}
	return c.MockClient.GetSetupExperienceSoftware(platform, teamID)
}

func TestGenerateSoftwareScriptFileExtensions(t *testing.T) {
	fleetClient := &MockClientPlatformPackages{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)

	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(cli.NewApp(), nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]any),
		AppConfig:    appConfig,
		SoftwareList: make(map[uint]Software),
	}

	_, err = cmd.generateSoftware("fleets/some-team.yml", 2, "some-team", false)
	require.NoError(t, err)

	// Linux packages get shell scripts.
	require.Equal(t, "linux install", cmd.FilesToWrite["lib/some-team/scripts/linux-package-linux-install.sh"])
	require.Equal(t, "linux post-install", cmd.FilesToWrite["lib/some-team/scripts/linux-package-linux-postinstall.sh"])
	require.Equal(t, "linux uninstall", cmd.FilesToWrite["lib/some-team/scripts/linux-package-linux-uninstall.sh"])

	// Windows packages get PowerShell scripts.
	require.Equal(t, "windows install", cmd.FilesToWrite["lib/some-team/scripts/windows-package-windows-install.ps1"])
	require.Equal(t, "windows post-install", cmd.FilesToWrite["lib/some-team/scripts/windows-package-windows-postinstall.ps1"])
	require.Equal(t, "windows uninstall", cmd.FilesToWrite["lib/some-team/scripts/windows-package-windows-uninstall.ps1"])
}

const (
	santaHashA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	santaHashB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

type MockClientInHouseApp struct {
	MockClient
}

func (c *MockClientInHouseApp) ListSoftwareTitles(query string) ([]fleet.SoftwareTitleListResult, error) {
	if query == "available_for_install=1&fleet_id=9&order_key=name" {
		return []fleet.SoftwareTitleListResult{
			{
				ID:         20,
				Name:       "Acme",
				HashSHA256: new("acme-ipa-hash"),
				Packages:   []fleet.SoftwarePackageListItem{{Name: "acme.ipa", Platform: "ios", Version: "1.0"}},
			},
			{
				ID:         21,
				Name:       "Acme",
				HashSHA256: new("acme-ipa-hash"),
				Packages:   []fleet.SoftwarePackageListItem{{Name: "acme.ipa", Platform: "ipados", Version: "1.0"}},
			},
		}, nil
	}
	if query == "available_for_install=1&fleet_id=10&order_key=name" {
		return []fleet.SoftwareTitleListResult{
			{
				ID:               30,
				Name:             "Hello World",
				BundleIdentifier: new("com.example.hello"),
				HashSHA256:       new("hello-ipa-hash"),
				Packages:         []fleet.SoftwarePackageListItem{{Name: "HelloWorld.ipa", Platform: "ios", Version: "1.0"}},
			},
			{
				ID:               31,
				Name:             "Hello World",
				BundleIdentifier: new("com.example.hello"),
				HashSHA256:       new("hello-ipa-hash"),
				Packages:         []fleet.SoftwarePackageListItem{{Name: "HelloWorld.ipa", Platform: "ipados", Version: "1.0"}},
			},
			{
				ID:               32,
				Name:             "Hello Other",
				BundleIdentifier: new("com.example.other"),
				HashSHA256:       new("other-ipa-hash"),
				Packages:         []fleet.SoftwarePackageListItem{{Name: "HelloWorld.ipa", Platform: "ios", Version: "1.0"}},
			},
			{
				ID:               33,
				Name:             "Hello Other",
				BundleIdentifier: new("com.example.other"),
				HashSHA256:       new("other-ipa-hash"),
				Packages:         []fleet.SoftwarePackageListItem{{Name: "HelloWorld.ipa", Platform: "ipados", Version: "1.0"}},
			},
			{
				ID:               34,
				Name:             "Hello World Mac",
				BundleIdentifier: new("com.example.hello"),
				HashSHA256:       new("hello-pkg-hash"),
				Packages:         []fleet.SoftwarePackageListItem{{Name: "HelloWorld.pkg", Platform: "darwin", Version: "1.0"}},
			},
			{
				ID:               35,
				Name:             "Hello World",
				BundleIdentifier: new("com.example.hello"),
				HashSHA256:       new("hello-tvos-ipa-hash"),
				Packages:         []fleet.SoftwarePackageListItem{{Name: "HelloWorld.ipa", Platform: "tvos", Version: "1.0"}},
			},
		}, nil
	}
	if query == "available_for_install=1&fleet_id=11&order_key=name" {
		return []fleet.SoftwareTitleListResult{
			{
				ID:               40,
				Name:             "Budget",
				BundleIdentifier: new("com.example.budget"),
				HashSHA256:       new("budget-ipa-hash"),
				Packages:         []fleet.SoftwarePackageListItem{{Name: "Budget.ipa", Platform: "ios", Version: "1.0"}},
			},
			{
				ID:               41,
				Name:             "Budget",
				BundleIdentifier: new("com.example.budget.beta"),
				HashSHA256:       new("budget-beta-ipa-hash"),
				Packages:         []fleet.SoftwarePackageListItem{{Name: "BudgetBeta.ipa", Platform: "ios", Version: "1.1"}},
			},
		}, nil
	}
	return c.MockClient.ListSoftwareTitles(query)
}

func (c *MockClientInHouseApp) GetSoftwareTitleByID(id uint, teamID *uint) (*fleet.SoftwareTitle, error) {
	switch id {
	case 20:
		return &fleet.SoftwareTitle{
			ID:       20,
			Name:     "Acme",
			Packages: []fleet.SoftwareInstaller{{Name: "acme.ipa", Platform: "ios", URL: "https://example.com/acme.ipa"}},
		}, nil
	case 21:
		return &fleet.SoftwareTitle{
			ID:       21,
			Name:     "Acme",
			Packages: []fleet.SoftwareInstaller{{Name: "acme.ipa", Platform: "ipados", URL: "https://example.com/acme.ipa"}},
		}, nil
	case 30:
		return &fleet.SoftwareTitle{
			ID:               30,
			Name:             "Hello World",
			BundleIdentifier: new("com.example.hello"),
			Packages:         []fleet.SoftwareInstaller{{Name: "HelloWorld.ipa", Platform: "ios", URL: "https://example.com/hello/HelloWorld.ipa"}},
		}, nil
	case 32:
		return &fleet.SoftwareTitle{
			ID:               32,
			Name:             "Hello Other",
			BundleIdentifier: new("com.example.other"),
			Packages:         []fleet.SoftwareInstaller{{Name: "HelloWorld.ipa", Platform: "ios", URL: "https://example.com/other/HelloWorld.ipa"}},
		}, nil
	case 34:
		return &fleet.SoftwareTitle{
			ID:               34,
			Name:             "Hello World Mac",
			BundleIdentifier: new("com.example.hello"),
			Packages:         []fleet.SoftwareInstaller{{Name: "HelloWorld.pkg", Platform: "darwin", URL: "https://example.com/hello/HelloWorld.pkg"}},
		}, nil
	case 35:
		return &fleet.SoftwareTitle{
			ID:               35,
			Name:             "Hello World",
			BundleIdentifier: new("com.example.hello"),
			Packages:         []fleet.SoftwareInstaller{{Name: "HelloWorld.ipa", Platform: "tvos", URL: "https://example.com/hello-tvos/HelloWorld.ipa"}},
		}, nil
	case 40:
		return &fleet.SoftwareTitle{
			ID:               40,
			Name:             "Budget",
			BundleIdentifier: new("com.example.budget"),
			Packages:         []fleet.SoftwareInstaller{{Name: "Budget.ipa", Platform: "ios", URL: "https://example.com/Budget.ipa", Configuration: json.RawMessage(`"<dict>budget</dict>"`)}},
		}, nil
	case 41:
		return &fleet.SoftwareTitle{
			ID:               41,
			Name:             "Budget",
			BundleIdentifier: new("com.example.budget.beta"),
			Packages:         []fleet.SoftwareInstaller{{Name: "BudgetBeta.ipa", Platform: "ios", URL: "https://example.com/BudgetBeta.ipa", Configuration: json.RawMessage(`"<dict>budget beta</dict>"`)}},
		}, nil
	default:
		return c.MockClient.GetSoftwareTitleByID(id, teamID)
	}
}

func (c *MockClientInHouseApp) GetSetupExperienceSoftware(platform string, teamID uint) ([]fleet.SoftwareTitleListResult, error) {
	if teamID == 11 {
		return []fleet.SoftwareTitleListResult{}, nil
	}
	if teamID == 10 && strings.Contains(platform, "ios") {
		return []fleet.SoftwareTitleListResult{
			{
				ID:               30,
				Name:             "Hello World",
				BundleIdentifier: new("com.example.hello"),
				HashSHA256:       new("hello-ipa-hash"),
				Packages:         []fleet.SoftwarePackageListItem{{Name: "HelloWorld.ipa", Platform: "ios", Version: "1.0", InstallDuringSetup: new(false)}},
			},
			{
				ID:               31,
				Name:             "Hello World",
				BundleIdentifier: new("com.example.hello"),
				HashSHA256:       new("hello-ipa-hash"),
				Packages:         []fleet.SoftwarePackageListItem{{Name: "HelloWorld.ipa", Platform: "ipados", Version: "1.0", InstallDuringSetup: new(true)}},
			},
			{
				ID:               32,
				Name:             "Hello Other",
				BundleIdentifier: new("com.example.other"),
				HashSHA256:       new("other-ipa-hash"),
				Packages:         []fleet.SoftwarePackageListItem{{Name: "HelloWorld.ipa", Platform: "ios", Version: "1.0", InstallDuringSetup: new(true)}},
			},
			{
				ID:               33,
				Name:             "Hello Other",
				BundleIdentifier: new("com.example.other"),
				HashSHA256:       new("other-ipa-hash"),
				Packages:         []fleet.SoftwarePackageListItem{{Name: "HelloWorld.ipa", Platform: "ipados", Version: "1.0", InstallDuringSetup: new(false)}},
			},
			{
				ID:               35,
				Name:             "Hello World",
				BundleIdentifier: new("com.example.hello"),
				HashSHA256:       new("hello-tvos-ipa-hash"),
				Packages:         []fleet.SoftwarePackageListItem{{Name: "HelloWorld.ipa", Platform: "tvos", Version: "1.0", InstallDuringSetup: new(true)}},
			},
		}, nil
	}
	if teamID != 9 && teamID != 10 {
		return c.MockClient.GetSetupExperienceSoftware(platform, teamID)
	}
	// In-house apps surface whenever the platform list includes a mobile
	// platform, so the generator's combined query returns them; the "macos"
	// cross-selection query does not.
	if strings.Contains(platform, "ios") {
		return []fleet.SoftwareTitleListResult{
			{
				ID:         20,
				Name:       "Acme",
				HashSHA256: new("acme-ipa-hash"),
				Packages:   []fleet.SoftwarePackageListItem{{Name: "acme.ipa", Platform: "ios", Version: "1.0", InstallDuringSetup: new(false)}},
			},
			{
				ID:         21,
				Name:       "Acme",
				HashSHA256: new("acme-ipa-hash"),
				Packages:   []fleet.SoftwarePackageListItem{{Name: "acme.ipa", Platform: "ipados", Version: "1.0", InstallDuringSetup: new(true)}},
			},
		}, nil
	}
	return []fleet.SoftwareTitleListResult{}, nil
}

// TestGenerateSoftwareInHouseAppSetupExperience covers the .ipa dedup in
// generate: the iOS title is seen first and unflagged, only the iPadOS sibling
// is selected for setup experience, and the single emitted entry must still
// carry the selection as setup_experience_platform.
func TestGenerateSoftwareInHouseAppSetupExperience(t *testing.T) {
	fleetClient := &MockClientInHouseApp{}
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(&cli.App{}, nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]any),
		SoftwareList: make(map[uint]Software),
		ScriptList:   make(map[uint]string),
	}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)
	cmd.AppConfig = appConfig

	cmd.FilesToWrite["fleets/test.yml"] = map[string]any{}

	res, err := cmd.generateSoftware("fleets/test.yml", 9, "team-a", false)
	require.NoError(t, err)
	require.NotNil(t, res)

	packages, ok := res["packages"].([]map[string]any)
	require.True(t, ok, "expected packages in result")
	require.Len(t, packages, 1, "the two .ipa titles must dedupe to one entry")

	pkg := packages[0]
	assert.Equal(t, "ipados", pkg["setup_experience_platform"])
	_, hasBoolean := pkg["setup_experience"]
	assert.False(t, hasBoolean, "per-platform selection must not emit the setup_experience boolean")

	// Generate a fleet with two in-house apps that share the HelloWorld.ipa filename but have
	// different bundle identifiers, each app should get its own entry and setup platform. A macOS
	// package with the same bundle identifier as an in-house app should get no setup platform. A
	// tvOS .ipa with the same bundle identifier as an iOS one is a separate archive with its own entry.
	cmd.FilesToWrite["fleets/same-filename.yml"] = map[string]any{}
	res, err = cmd.generateSoftware("fleets/same-filename.yml", 10, "same-filename", false)
	require.NoError(t, err)
	packages, ok = res["packages"].([]map[string]any)
	require.True(t, ok, "expected packages in result")
	require.Len(t, packages, 4)
	require.Equal(t, "https://example.com/hello/HelloWorld.ipa", packages[0]["url"])
	require.Equal(t, "ipados", packages[0]["setup_experience_platform"])
	require.Equal(t, "https://example.com/other/HelloWorld.ipa", packages[1]["url"])
	require.Equal(t, "ios", packages[1]["setup_experience_platform"])
	require.Equal(t, "https://example.com/hello/HelloWorld.pkg", packages[2]["url"])
	require.NotContains(t, packages[2], "setup_experience_platform")
	require.Equal(t, "https://example.com/hello-tvos/HelloWorld.ipa", packages[3]["url"])
	require.Equal(t, "tvos", packages[3]["setup_experience_platform"])

	// Generate a fleet with two in-house apps that have the same title name and platform,
	// each app should get its own configuration file.
	cmd.FilesToWrite["fleets/same-name.yml"] = map[string]any{}
	res, err = cmd.generateSoftware("fleets/same-name.yml", 11, "same-name", false)
	require.NoError(t, err)
	packages, ok = res["packages"].([]map[string]any)
	require.True(t, ok, "expected packages in result")
	require.Len(t, packages, 2)
	require.Equal(t, map[string]any{"path": "../lib/same-name/software/budget-ios-config.xml"}, packages[0]["configuration"])
	require.Equal(t, map[string]any{"path": "../lib/same-name/software/budget-ios-2-config.xml"}, packages[1]["configuration"])
	require.Equal(t, []byte("<dict>budget</dict>"), cmd.FilesToWrite["lib/same-name/software/budget-ios-config.xml"])
	require.Equal(t, []byte("<dict>budget beta</dict>"), cmd.FilesToWrite["lib/same-name/software/budget-ios-2-config.xml"])
}

type MockClientMultiPackage struct {
	MockClient
}

func (c *MockClientMultiPackage) ListSoftwareTitles(query string) ([]fleet.SoftwareTitleListResult, error) {
	if query == "available_for_install=1&fleet_id=2&order_key=name" {
		return []fleet.SoftwareTitleListResult{{
			ID:         7,
			Name:       "Santa",
			HashSHA256: new(santaHashA),
			Packages: []fleet.SoftwarePackageListItem{
				{InstallerID: 71, HashSHA256: santaHashA, Name: "santa-2026.2.pkg", Platform: "darwin", Version: "2026.2"},
				{InstallerID: 72, HashSHA256: santaHashB, Name: "santa-2026.4.pkg", Platform: "darwin", Version: "2026.4"},
			},
		}}, nil
	}
	return c.MockClient.ListSoftwareTitles(query)
}

func (c *MockClientMultiPackage) GetSoftwareTitleByID(id uint, teamID *uint) (*fleet.SoftwareTitle, error) {
	if id == 7 {
		return &fleet.SoftwareTitle{
			ID:          7,
			Name:        "Santa",
			DisplayName: "Santa Security",
			Packages: []fleet.SoftwareInstaller{
				{
					StorageID:         santaHashA,
					URL:               "https://example.com/santa-2026.2.pkg",
					Platform:          "darwin",
					InstallScript:     "install A",
					PostInstallScript: "post A",
					SelfService:       true,
					LabelsIncludeAll:  []fleet.SoftwareScopeLabel{{LabelName: "macOS"}},
				},
				{
					StorageID:        santaHashB,
					URL:              "https://example.com/santa-2026.4.pkg",
					Platform:         "darwin",
					InstallScript:    "install B",
					SelfService:      true,
					Categories:       []string{"Productivity"},
					LabelsIncludeAll: []fleet.SoftwareScopeLabel{{LabelName: "macOS"}, {LabelName: "IT test team"}},
				},
			},
		}, nil
	}
	return c.MockClient.GetSoftwareTitleByID(id, teamID)
}

func (c *MockClientMultiPackage) GetSetupExperienceSoftware(platform string, teamID uint) ([]fleet.SoftwareTitleListResult, error) {
	if teamID == 2 {
		return []fleet.SoftwareTitleListResult{}, nil
	}
	return c.MockClient.GetSetupExperienceSoftware(platform, teamID)
}

func TestGenerateSoftwareMultiplePackages(t *testing.T) {
	fleetClient := &MockClientMultiPackage{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(cli.NewApp(), nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]any),
		AppConfig:    appConfig,
		SoftwareList: make(map[uint]Software),
	}

	res, err := cmd.generateSoftware("fleets/team-a.yml", 2, "team-a", false)
	require.NoError(t, err)

	// the fleet file references the title's packages by a single path entry
	packages := res["packages"].([]map[string]any)
	require.Len(t, packages, 1)
	require.Equal(t, "Santa Security", packages[0]["display_name"])

	// that path points at a package YAML file holding a two-item list, first-added
	// first, with the per-package fields inline
	listPath := strings.TrimPrefix(packages[0]["path"].(string), "../")
	list := cmd.FilesToWrite[listPath].([]map[string]any)
	require.Len(t, list, 2)

	require.Equal(t, santaHashA, list[0]["hash_sha256"])
	require.Equal(t, "https://example.com/santa-2026.2.pkg", list[0]["url"])
	require.Equal(t, true, list[0]["self_service"])
	require.Equal(t, []string{"macOS"}, list[0]["labels_include_all"])
	require.NotContains(t, list[0], "categories")

	require.Equal(t, santaHashB, list[1]["hash_sha256"])
	require.Equal(t, []string{"Productivity"}, list[1]["categories"])
	require.Equal(t, []string{"macOS", "IT test team"}, list[1]["labels_include_all"])

	// policies reference each package by its own installer ID, hash and comment
	require.Len(t, cmd.SoftwareList[7].Packages, 2)
	require.Equal(t, santaHashA, cmd.SoftwareList[7].Packages[71].Hash)
	require.Equal(t, santaHashB, cmd.SoftwareList[7].Packages[72].Hash)
	require.NotEqual(t, cmd.SoftwareList[7].Packages[71].Comment, cmd.SoftwareList[7].Packages[72].Comment)
	commentsByToken := make(map[string]string)
	for _, comment := range cmd.Comments {
		commentsByToken[comment.Token] = comment.Comment
	}
	require.Contains(t, commentsByToken[cmd.SoftwareList[7].Packages[71].Comment], "version 2026.2")
	require.Contains(t, commentsByToken[cmd.SoftwareList[7].Packages[72].Comment], "version 2026.4")

	// each package's install script is written to its own file, referenced by a path
	// relative to the package YAML file's directory
	pkgDir := filepath.Dir(listPath)
	installA := filepath.Join(pkgDir, list[0]["install_script"].(map[string]any)["path"].(string))
	installB := filepath.Join(pkgDir, list[1]["install_script"].(map[string]any)["path"].(string))
	require.Equal(t, "install A", cmd.FilesToWrite[installA])
	require.Equal(t, "install B", cmd.FilesToWrite[installB])
	require.NotEqual(t, installA, installB)

	// post_install_script is written per package as its own side file
	postA := filepath.Join(pkgDir, list[0]["post_install_script"].(map[string]any)["path"].(string))
	require.Equal(t, "post A", cmd.FilesToWrite[postA])
	require.NotContains(t, list[1], "post_install_script")
}

func TestGeneratePolicies(t *testing.T) {
	// Get the test app config.
	fleetClient := &MockClient{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)

	// Create the command.
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(cli.NewApp(), nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]any),
		AppConfig:    appConfig,
		SoftwareList: map[uint]Software{
			1: {
				Packages: map[uint]SoftwarePackage{
					100: {
						Hash:    "team-software-hash",
						Comment: "__TEAM_SOFTWARE_COMMENT_TOKEN__",
					},
				},
			},
			2: {
				AppStoreId: "1234567890",
			},
			8: {
				MaintainedAppID: 1,
				Slug:            "fma1/darwin",
			},
			11: {
				MaintainedAppID: 4,
				Slug:            "fma4/darwin",
			},
			13: {
				MaintainedAppID: 5,
				Slug:            "fma5/darwin",
			},
			10: {
				MaintainedAppID: 3,
				Slug:            "fma3/windows",
			},
		},
		ScriptList: map[uint]string{
			1: "/path/to/script1.sh",
		},
	}

	policiesRaw, err := cmd.generatePolicies(nil, "default.yml")
	require.NoError(t, err)
	require.NotNil(t, policiesRaw)
	var generatedPolicies []map[string]any
	b, err := yaml.Marshal(policiesRaw)
	require.NoError(t, err)
	fmt.Println("generated global policies raw:\n", string(b)) // Debugging line
	err = yaml.Unmarshal(b, &generatedPolicies)
	require.NoError(t, err)

	// Get the expected org settings YAML.
	b, err = os.ReadFile("./testdata/generateGitops/expectedGlobalPolicies.yaml")
	require.NoError(t, err)
	var expectedPolicies []map[string]any
	err = yaml.Unmarshal(b, &expectedPolicies)
	require.NoError(t, err)

	// Compare.
	require.Equal(t, expectedPolicies, generatedPolicies)

	// Generate policies for a team.
	// Note that nested keys here may be strings,
	// so we'll JSON marshal and unmarshal to a map for comparison.

	var expectedTeamPolicies []map[string]any
	var generatedTeamPolicies []map[string]any
	policiesRaw, err = cmd.generatePolicies(new(uint(1)), "some_team")
	require.NoError(t, err)
	require.NotNil(t, policiesRaw)
	b, err = yaml.Marshal(policiesRaw)
	require.NoError(t, err)
	fmt.Println("generated team policies raw:\n", string(b)) // Debugging line
	err = yaml.Unmarshal(b, &generatedTeamPolicies)
	require.NoError(t, err)

	// Get the expected org settings YAML.
	b, err = os.ReadFile("./testdata/generateGitops/expectedTeamPolicies.yaml")
	require.NoError(t, err)
	err = yaml.Unmarshal(b, &expectedTeamPolicies)
	require.NoError(t, err)

	// Compare.
	require.Equal(t, expectedTeamPolicies, generatedTeamPolicies)

	// Generate policies that install different packages of the same software title, for a
	// team and for unassigned hosts. Each policy gets the hash and comment of its own package.
	cmd.Client = &MockClient{WithMultiPackagePolicies: true}
	cmd.SoftwareList[14] = Software{
		Packages: map[uint]SoftwarePackage{
			200: {Hash: "first-package-hash", Comment: "__FIRST_PACKAGE_COMMENT_TOKEN__"},
			201: {Hash: "second-package-hash", Comment: "__SECOND_PACKAGE_COMMENT_TOKEN__"},
		},
	}

	for _, multiPackageTeamID := range []uint{0, 1} {
		cmd.Messages = Messages{}
		policiesRaw, err = cmd.generatePolicies(new(multiPackageTeamID), "some_team")
		require.NoError(t, err)
		require.GreaterOrEqual(t, len(policiesRaw), 3)
		multiPackagePolicies := policiesRaw[len(policiesRaw)-3:]
		require.Equal(t, "Team install policy for first package", multiPackagePolicies[0]["name"])
		require.Equal(t, map[string]any{"hash_sha256": "first-package-hash __FIRST_PACKAGE_COMMENT_TOKEN__"}, multiPackagePolicies[0]["install_software"])
		require.Equal(t, "Team install policy for second package", multiPackagePolicies[1]["name"])
		require.Equal(t, map[string]any{"hash_sha256": "second-package-hash __SECOND_PACKAGE_COMMENT_TOKEN__"}, multiPackagePolicies[1]["install_software"])

		// a policy pinned to an installer that is not on the title gets the hash placeholder and a note
		require.Equal(t, "Team install policy for missing package", multiPackagePolicies[2]["name"])
		missingPackageInstall, ok := multiPackagePolicies[2]["install_software"].(map[string]any)
		require.True(t, ok)
		require.Contains(t, missingPackageInstall["hash_sha256"], "___GITOPS_COMMENT_")
		require.Len(t, cmd.Messages.Notes, 1)
		require.Contains(t, cmd.Messages.Notes[0].Note, "Team install policy for missing package")
	}
}

func TestGenerateQueries(t *testing.T) {
	// Get the test app config.
	fleetClient := &MockClient{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)

	// Create the command.
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(cli.NewApp(), nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]interface{}),
		AppConfig:    appConfig,
	}

	queriesRaw, err := cmd.generateQueries(nil)
	require.NoError(t, err)
	require.NotNil(t, queriesRaw)
	var queries []map[string]interface{}
	b, err := yaml.Marshal(queriesRaw)
	require.NoError(t, err)
	fmt.Println("queries raw:\n", string(b)) // Debugging line
	err = yaml.Unmarshal(b, &queries)
	require.NoError(t, err)

	// Get the expected org settings YAML.
	b, err = os.ReadFile("./testdata/generateGitops/expectedGlobalReports.yaml")
	require.NoError(t, err)
	var expectedQueries []map[string]interface{}
	err = yaml.Unmarshal(b, &expectedQueries)
	require.NoError(t, err)

	// Compare.
	require.Equal(t, expectedQueries, queries)

	// Generate queries for a team.
	// Note that nested keys here may be strings,
	// so we'll JSON marshal and unmarshal to a map for comparison.
	queriesRaw, err = cmd.generateQueries(ptr.Uint(1))
	require.NoError(t, err)
	require.NotNil(t, queriesRaw)
	b, err = yaml.Marshal(queriesRaw)
	require.NoError(t, err)
	fmt.Println("queries raw:\n", string(b)) // Debugging line
	err = yaml.Unmarshal(b, &queries)
	require.NoError(t, err)

	// Get the expected org settings YAML.
	b, err = os.ReadFile("./testdata/generateGitops/expectedTeamReports.yaml")
	require.NoError(t, err)
	err = yaml.Unmarshal(b, &expectedQueries)
	require.NoError(t, err)

	// Compare.
	require.Equal(t, expectedQueries, queries)
}

func TestGenerateLabels(t *testing.T) {
	// Get the test app config.
	fleetClient := &MockClient{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)

	// Create the command.
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(cli.NewApp(), nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]interface{}),
		AppConfig:    appConfig,
	}

	labelsRaw, err := cmd.generateLabels(nil)
	require.NoError(t, err)
	require.NotNil(t, labelsRaw)
	var labels []map[string]interface{}
	b, err := yaml.Marshal(labelsRaw)
	require.NoError(t, err)
	err = yaml.Unmarshal(b, &labels)
	require.NoError(t, err)

	// Get the expected org settings YAML.
	b, err = os.ReadFile("./testdata/generateGitops/expectedLabels.yaml")
	require.NoError(t, err)
	var expectedLabels []map[string]any
	err = yaml.Unmarshal(b, &expectedLabels)
	require.NoError(t, err)

	// Compare.
	require.Equal(t, expectedLabels, labels)

	teamLabels, err := cmd.generateLabels(&fleet.Team{ID: 1})
	require.NoError(t, err)
	require.Empty(t, teamLabels)
}

func verifyControlsHasMacosSetup(t *testing.T, controlsRaw map[string]interface{}) {
	macosSetup, ok := controlsRaw["setup_experience"].(string)
	require.True(t, ok, "Expected setup_experience section to be a string")
	require.Equal(t, macosSetup, "TODO: update with your setup_experience configuration")
}

func TestGenerateControlsAndMDMWithoutMDMEnabledAndConfigured(t *testing.T) {
	// Get the test app config.
	fleetClient := &MockClient{WithoutVPP: true}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)
	appConfig.MDM.EnabledAndConfigured = false
	appConfig.MDM.WindowsEnabledAndConfigured = false
	appConfig.MDM.AppleBusinessManager = optjson.Slice[fleet.MDMAppleABMAssignmentInfo]{}
	appConfig.MDM.AppleServerURL = ""
	appConfig.MDM.EndUserAuthentication = fleet.MDMEndUserAuthentication{}

	// Create the command.
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(cli.NewApp(), nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]interface{}),
		AppConfig:    appConfig,
		ScriptList:   make(map[uint]string),
	}
	// teamId=6 is unhandled for MDM APIs to make sure the APIs to get MDM stuff
	// aren't called if MDM is not enabled and configured.
	controlsRaw, err := cmd.generateControls(ptr.Uint(6), "some_team", nil)
	require.NoError(t, err)
	require.Contains(t, controlsRaw, "scripts") // Uploading scripts does not require MDM turned on.
	require.Empty(t, controlsRaw["scripts"])

	// teamId=6 is unhandled for MDM APIs to make sure the APIs to get MDM stuff
	// aren't called if MDM is not enabled and configured.
	mdmRaw, err := cmd.generateMDM(&appConfig.MDM)
	require.NoError(t, err)
	// Verify all keys are set to empty.
	for _, key := range []string{
		"apple_business",
		"apple_server_url",
		"end_user_authentication",
		"end_user_license_agreement",
		"windows_eula",
		"volume_purchasing_program",
	} {
		require.Contains(t, mdmRaw, key)
		require.Empty(t, mdmRaw[key])
	}
}

// Disk encryption and key escrow moved from the flat controls.enable_disk_encryption
// and controls.windows_require_bitlocker_pin keys to per-platform ones. DoGitOps
// rejects a file that carries a flat key and its per-platform equivalent, so the
// generator must emit only the per-platform keys — and must read them from the
// right source, which differs between a real fleet and "no team".
func TestGenerateControlsDiskEncryption(t *testing.T) {
	newCmd := func(t *testing.T, client *MockClient) *GenerateGitopsCommand {
		t.Helper()
		appConfig, err := client.GetAppConfig()
		require.NoError(t, err)
		return &GenerateGitopsCommand{
			Client:       client,
			CLI:          cli.NewContext(cli.NewApp(), nil, nil),
			Messages:     Messages{},
			FilesToWrite: make(map[string]any),
			AppConfig:    appConfig,
			ScriptList:   make(map[uint]string),
		}
	}

	// Deliberately the inverse of appConfig.json's global values, so that which
	// source won is visible in the assertion.
	fleetMDM := func() *fleet.TeamMDM {
		return &fleet.TeamMDM{
			MacOSSettings: fleet.MacOSSettings{
				EnableDiskEncryption:          optjson.SetBool(true),
				EnableEscrowDiskEncryptionKey: optjson.SetBool(false),
			},
			WindowsSettings: fleet.WindowsSettings{
				EnableDiskEncryption: optjson.SetBool(false),
				RequireBitLockerPIN:  optjson.SetBool(false),
			},
			LinuxSettings: fleet.LinuxSettings{
				EnableEscrowDiskEncryptionKey: optjson.SetBool(false),
			},
		}
	}

	type diskEncryption struct {
		macOS, macOSEscrow, windows, bitLockerPIN, linuxEscrow bool
	}

	assertDiskEncryption := func(t *testing.T, controls map[string]any, want diskEncryption) {
		t.Helper()

		apple, ok := controls["apple_settings"].(map[string]any)
		require.True(t, ok, "expected an apple_settings section")
		require.Equal(t, want.macOS, apple["enable_disk_encryption"])
		require.Equal(t, want.macOSEscrow, apple["enable_escrow_disk_encryption_key"])

		windows, ok := controls["windows_settings"].(map[string]any)
		require.True(t, ok, "expected a windows_settings section")
		require.Equal(t, want.windows, windows["enable_disk_encryption"])
		require.Equal(t, want.bitLockerPIN, windows["require_bitlocker_pin"])

		linux, ok := controls["linux_settings"].(map[string]any)
		require.True(t, ok, "expected a linux_settings section")
		require.Equal(t, want.linuxEscrow, linux["enable_escrow_disk_encryption_key"])

		// Emitting either deprecated flat key next to the per-platform ones
		// would make every generated file fail on apply.
		require.NotContains(t, controls, "enable_disk_encryption")
		require.NotContains(t, controls, "windows_require_bitlocker_pin")
	}

	// appConfig.json's global values.
	globalWant := diskEncryption{macOSEscrow: true, windows: true, linuxEscrow: true}

	t.Run("a fleet uses its own settings", func(t *testing.T) {
		controls, err := newCmd(t, &MockClient{}).generateControls(new(uint(1)), "some_team", fleetMDM())
		require.NoError(t, err)
		assertDiskEncryption(t, controls, diskEncryption{macOS: true})
	})

	// "No team" is stored on the global config, so the global values must win
	// over whatever fleet config is passed in.
	t.Run("no team uses the global settings", func(t *testing.T) {
		controls, err := newCmd(t, &MockClient{}).generateControls(new(uint(0)), "no_team", fleetMDM())
		require.NoError(t, err)
		assertDiskEncryption(t, controls, globalWant)
	})

	t.Run("global uses the global settings", func(t *testing.T) {
		controls, err := newCmd(t, &MockClient{}).generateControls(nil, "", fleetMDM())
		require.NoError(t, err)
		assertDiskEncryption(t, controls, globalWant)
	})

	// Disk encryption is a Premium feature: emitting the keys on Free would
	// generate a file the server rejects.
	t.Run("free tier omits every key", func(t *testing.T) {
		controls, err := newCmd(t, &MockClient{IsFree: true}).generateControls(new(uint(1)), "some_team", fleetMDM())
		require.NoError(t, err)

		if apple, ok := controls["apple_settings"].(map[string]any); ok {
			require.NotContains(t, apple, "enable_disk_encryption")
			require.NotContains(t, apple, "enable_escrow_disk_encryption_key")
		}
		if windows, ok := controls["windows_settings"].(map[string]any); ok {
			require.NotContains(t, windows, "enable_disk_encryption")
			require.NotContains(t, windows, "require_bitlocker_pin")
		}
		require.NotContains(t, controls, "linux_settings")
		require.NotContains(t, controls, "enable_disk_encryption")
		require.NotContains(t, controls, "windows_require_bitlocker_pin")
	})
}

// These are org-level settings, so they belong only in the file holding the global controls:
// default.yml on Free, unassigned.yml on Premium.
func TestGenerateControlsMDMEnabledAndConfigured(t *testing.T) {
	cases := []struct {
		name       string
		isFree     bool
		teamID     *uint
		mdmEnabled bool
		wantEmit   bool
	}{
		{name: "free global, MDM on", isFree: true, teamID: nil, mdmEnabled: true, wantEmit: true},
		{name: "free global, MDM off", isFree: true, teamID: nil, mdmEnabled: false, wantEmit: false},
		{name: "premium unassigned, MDM on", teamID: new(uint(0)), mdmEnabled: true, wantEmit: true},
		{name: "premium unassigned, MDM off", teamID: new(uint(0)), mdmEnabled: false, wantEmit: false},
		{name: "premium fleet, MDM on", teamID: new(uint(1)), mdmEnabled: true, wantEmit: false},
		{name: "premium fleet, MDM off", teamID: new(uint(1)), mdmEnabled: false, wantEmit: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := &MockClient{IsFree: tc.isFree}
			appConfig, err := client.GetAppConfig()
			require.NoError(t, err)
			appConfig.MDM.WindowsEnabledAndConfigured = tc.mdmEnabled
			appConfig.MDM.AndroidEnabledAndConfigured = tc.mdmEnabled
			cmd := &GenerateGitopsCommand{
				Client:       client,
				CLI:          cli.NewContext(cli.NewApp(), nil, nil),
				Messages:     Messages{},
				FilesToWrite: make(map[string]any),
				AppConfig:    appConfig,
				ScriptList:   make(map[uint]string),
			}

			controls, err := cmd.generateControls(tc.teamID, "some_team", &fleet.TeamMDM{})
			require.NoError(t, err)

			for _, key := range []string{"windows_mdm_enabled", "android_enabled_and_configured"} {
				if tc.wantEmit {
					assert.Equal(t, true, controls[key], key)
				} else {
					assert.NotContains(t, controls, key)
				}
			}
		})
	}
}

func TestGenerateMDMVPPTokens(t *testing.T) {
	tests := []struct {
		name      string
		vppTokens []*fleet.VPPTokenDB
		expected  []fleet.MDMAppleVolumePurchasingProgramInfo
	}{
		{
			name:      "no VPP tokens",
			vppTokens: nil,
			expected:  nil,
		},
		{
			name: "single token with teams",
			vppTokens: []*fleet.VPPTokenDB{
				{
					ID:       1,
					Location: "Acme Inc.",
					Teams: []fleet.TeamTuple{
						{ID: 1, Name: "Workstations"},
						{ID: 2, Name: "Servers"},
					},
				},
			},
			expected: []fleet.MDMAppleVolumePurchasingProgramInfo{
				{Location: "Acme Inc.", Teams: []string{"Workstations", "Servers"}},
			},
		},
		{
			name: "multiple tokens with different teams",
			vppTokens: []*fleet.VPPTokenDB{
				{
					ID:       1,
					Location: "Acme Inc.",
					Teams: []fleet.TeamTuple{
						{ID: 1, Name: "Workstations"},
					},
				},
				{
					ID:       2,
					Location: "Widgets LLC",
					Teams: []fleet.TeamTuple{
						{ID: 2, Name: "Servers"},
						{ID: 0, Name: fleet.DisplayNameNoTeam},
					},
				},
			},
			expected: []fleet.MDMAppleVolumePurchasingProgramInfo{
				{Location: "Acme Inc.", Teams: []string{"Workstations"}},
				{Location: "Widgets LLC", Teams: []string{"Servers", fleet.DisplayNameNoTeam}},
			},
		},
		{
			name: "token assigned to all fleets (empty teams slice) is written as All fleets",
			vppTokens: []*fleet.VPPTokenDB{
				{
					ID:       1,
					Location: "Acme Inc.",
					Teams:    []fleet.TeamTuple{},
				},
			},
			expected: []fleet.MDMAppleVolumePurchasingProgramInfo{
				{Location: "Acme Inc.", Teams: []string{fleet.DisplayNameAllTeams}},
			},
		},
		{
			name: "token assigned to no fleets (nil teams slice) is written with no fleets",
			vppTokens: []*fleet.VPPTokenDB{
				{
					ID:       1,
					Location: "Acme Inc.",
					Teams:    nil,
				},
			},
			expected: []fleet.MDMAppleVolumePurchasingProgramInfo{
				{Location: "Acme Inc.", Teams: []string{}},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fleetClient := &MockClient{WithoutVPP: true}
			appConfig, err := fleetClient.GetAppConfig()
			require.NoError(t, err)

			// Use a wrapper to override the VPP tokens for this test case.
			wrapper := &vppMockClientWrapper{
				MockClient: fleetClient,
				vppTokens:  tt.vppTokens,
			}

			cmd := &GenerateGitopsCommand{
				Client:       wrapper,
				CLI:          cli.NewContext(cli.NewApp(), nil, nil),
				Messages:     Messages{},
				FilesToWrite: make(map[string]any),
				AppConfig:    appConfig,
				ScriptList:   make(map[uint]string),
			}

			mdmRaw, err := cmd.generateMDM(&appConfig.MDM)
			require.NoError(t, err)
			require.Contains(t, mdmRaw, "volume_purchasing_program")

			vppRaw := mdmRaw["volume_purchasing_program"]
			if tt.expected == nil {
				require.Nil(t, vppRaw)
			} else {
				vppResult, ok := vppRaw.([]fleet.MDMAppleVolumePurchasingProgramInfo)
				require.True(t, ok)
				require.Equal(t, tt.expected, vppResult)
			}
		})
	}

	t.Run("GetVPPTokens error", func(t *testing.T) {
		fleetClient := &MockClient{WithoutVPP: true}
		appConfig, err := fleetClient.GetAppConfig()
		require.NoError(t, err)

		wrapper := &vppMockClientWrapper{
			MockClient: fleetClient,
			vppErr:     errors.New("vpp tokens unavailable"),
		}

		cmd := &GenerateGitopsCommand{
			Client:       wrapper,
			CLI:          cli.NewContext(cli.NewApp(), nil, nil),
			Messages:     Messages{},
			FilesToWrite: make(map[string]any),
			AppConfig:    appConfig,
			ScriptList:   make(map[uint]string),
		}

		mdmRaw, err := cmd.generateMDM(&appConfig.MDM)
		require.Error(t, err)
		require.Nil(t, mdmRaw)
	})
}

// vppMockClientWrapper wraps MockClient but overrides GetVPPTokens.
type vppMockClientWrapper struct {
	*MockClient
	vppTokens []*fleet.VPPTokenDB
	vppErr    error
}

func (w *vppMockClientWrapper) GetVPPTokens() ([]*fleet.VPPTokenDB, error) {
	return w.vppTokens, w.vppErr
}

func TestSillyTeamNames(t *testing.T) {
	configureFMAManifestServer(t)
	sillyTeamNames := map[string]string{
		"🫆": "🫆.yml",
		"🪾": "🪾.yml",
		"🫜": "🫜.yml",
		"🪉": "🪉.yml",
		"🪏": "🪏.yml",
		"🫟": "🫟.yml",
		"👍": "👍.yml",
		"a/team\\with:all*the?footguns\"in<it>omg|": "aateambwithcalldtheefootgunsfingithomgi.yml",
	}

	fleetClient := &MockClient{}
	tempDir := os.TempDir() + "/" + uuid.New().String()

	t.Cleanup(func() {
		if err := os.RemoveAll(tempDir); err != nil {
			t.Fatalf("failed to remove temp dir: %v", err)
		}
	})

	for name, expectedFilename := range sillyTeamNames {
		t.Run(name, func(t *testing.T) {
			flagSet := flag.NewFlagSet("test", flag.ContinueOnError)
			flagSet.String("dir", tempDir, "")
			flagSet.Bool("force", true, "")
			fleetClient.TeamNameOverride = name
			action := createGenerateGitopsAction(fleetClient)
			buf := new(bytes.Buffer)
			cliContext := cli.NewContext(&cli.App{
				Name:      "test",
				Usage:     "test",
				Writer:    buf,
				ErrWriter: buf,
			}, flagSet, nil)
			// Get the test app config.
			err := action(cliContext)
			require.NoError(t, err, buf.String())

			// Expect a correctly-named .yaml
			tgtPath := filepath.Join(tempDir, "fleets", expectedFilename)
			_, err = os.Stat(tgtPath)
			require.NoError(t, err)
		})
	}
}

func TestReplaceAliasKeys(t *testing.T) {
	rules := map[string]aliasRule{
		"old_key":    {newKey: "new_key"},
		"nested_old": {newKey: "nested_new"},
	}

	t.Run("deleteOld=true removes old keys", func(t *testing.T) {
		data := map[string]any{
			"old_key":   "value1",
			"other_key": "value2",
		}
		replaceAliasKeys(data, rules, true)
		require.Equal(t, "value1", data["new_key"])
		_, exists := data["old_key"]
		require.False(t, exists, "old key should be removed when deleteOld=true")
		require.Equal(t, "value2", data["other_key"])
	})

	t.Run("deleteOld=false keeps both keys", func(t *testing.T) {
		data := map[string]any{
			"old_key":   "value1",
			"other_key": "value2",
		}
		replaceAliasKeys(data, rules, false)
		require.Equal(t, "value1", data["new_key"])
		require.Equal(t, "value1", data["old_key"])
		require.Equal(t, "value2", data["other_key"])
	})

	t.Run("nested maps and arrays", func(t *testing.T) {
		data := map[string]any{
			"outer": map[string]any{
				"nested_old": "nested_value",
			},
			"list": []any{
				map[string]any{"old_key": "in_array"},
			},
		}

		// deleteOld=true: old keys removed recursively
		replaceAliasKeys(data, rules, true)
		outer := data["outer"].(map[string]any)
		require.Equal(t, "nested_value", outer["nested_new"])
		_, exists := outer["nested_old"]
		require.False(t, exists)
		item := data["list"].([]any)[0].(map[string]any)
		require.Equal(t, "in_array", item["new_key"])
		_, exists = item["old_key"]
		require.False(t, exists)
	})

	t.Run("nested maps and arrays deleteOld=false", func(t *testing.T) {
		data := map[string]any{
			"outer": map[string]any{
				"nested_old": "nested_value",
			},
			"list": []any{
				map[string]any{"old_key": "in_array"},
			},
		}

		replaceAliasKeys(data, rules, false)
		outer := data["outer"].(map[string]any)
		require.Equal(t, "nested_value", outer["nested_new"])
		require.Equal(t, "nested_value", outer["nested_old"])
		item := data["list"].([]any)[0].(map[string]any)
		require.Equal(t, "in_array", item["new_key"])
		require.Equal(t, "in_array", item["old_key"])
	})

	t.Run("container key deleteOld=false: old keeps old children, new gets new children", func(t *testing.T) {
		rules := map[string]aliasRule{
			"old_container": {newKey: "new_container"},
			"child_old":     {newKey: "child_new"},
		}
		data := map[string]any{
			"old_container": map[string]any{
				"child_old": "val",
				"unchanged": "stays",
			},
		}
		replaceAliasKeys(data, rules, false)

		// Old container keeps original child keys only.
		oldC := data["old_container"].(map[string]any)
		require.Equal(t, "val", oldC["child_old"])
		_, exists := oldC["child_new"]
		require.False(t, exists, "old container should not gain new child key")
		require.Equal(t, "stays", oldC["unchanged"])

		// New container has children renamed.
		newC := data["new_container"].(map[string]any)
		require.Equal(t, "val", newC["child_new"])
		_, exists = newC["child_old"]
		require.False(t, exists, "new container should not have old child key")
		require.Equal(t, "stays", newC["unchanged"])
	})

	t.Run("container key deleteOld=true: children renamed, old container removed", func(t *testing.T) {
		rules := map[string]aliasRule{
			"old_container": {newKey: "new_container"},
			"child_old":     {newKey: "child_new"},
		}
		data := map[string]any{
			"old_container": map[string]any{
				"child_old": "val",
			},
		}
		replaceAliasKeys(data, rules, true)

		_, exists := data["old_container"]
		require.False(t, exists)
		newC := data["new_container"].(map[string]any)
		require.Equal(t, "val", newC["child_new"])
		_, exists = newC["child_old"]
		require.False(t, exists)
	})

	t.Run("nil map is safe", func(t *testing.T) {
		replaceAliasKeys(nil, rules, true)
		replaceAliasKeys(nil, rules, false)
		var m map[string]any
		replaceAliasKeys(m, rules, true)
	})

	// A scoped rule only renames inside the objects it belongs to, which is what keeps windows_settings.enable_managed_local_account (canonical)
	// from being rewritten by the setup_experience rename that shares its name.
	t.Run("scoped rule only applies inside its own object", func(t *testing.T) {
		scopedRules := map[string]aliasRule{
			"macos_setup": {newKey: "setup_experience"},
			"enable_managed_local_account": {
				newKey: "enable_create_local_admin_account",
				scope:  []string{"macos_setup", "setup_experience"},
			},
		}
		for _, deleteOld := range []bool{true, false} {
			data := map[string]any{
				"macos_setup":      map[string]any{"enable_managed_local_account": true},
				"windows_settings": map[string]any{"enable_managed_local_account": false},
			}
			replaceAliasKeys(data, scopedRules, deleteOld)

			require.Equal(t, map[string]any{"enable_create_local_admin_account": true}, data["setup_experience"])
			require.Equal(t, map[string]any{"enable_managed_local_account": false}, data["windows_settings"])
		}
	})
}

// orgLogoStub embeds *MockClient so the full generateGitopsClient interface is
// implemented; only GetOrgLogoContent is overridden so each test can drive the
// fetch outcome (200, 404, or generic error).
type orgLogoStub struct {
	*MockClient
	body        []byte
	contentType string
	err         error
}

func (s *orgLogoStub) GetOrgLogoContent(_ fleet.OrgLogoMode) ([]byte, string, error) {
	return s.body, s.contentType, s.err
}

// newOrgLogoCommand builds a minimal GenerateGitopsCommand for exercising
// generateOrgInfo / exportFleetHostedLogo without going through the full
// generate-gitops action.
func newOrgLogoCommand(t *testing.T, client generateGitopsClient, orgInfo fleet.OrgInfo) (*GenerateGitopsCommand, *bytes.Buffer) {
	t.Helper()
	errBuf := new(bytes.Buffer)
	return &GenerateGitopsCommand{
		Client: client,
		CLI: cli.NewContext(&cli.App{
			Writer:    new(bytes.Buffer),
			ErrWriter: errBuf,
		}, nil, nil),
		AppConfig: &fleet.EnrichedAppConfig{
			AppConfig: fleet.AppConfig{OrgInfo: orgInfo},
		},
		FilesToWrite: map[string]any{},
	}, errBuf
}

func TestGenerateGitopsExportOrgLogos(t *testing.T) {
	t.Parallel()

	pngBody := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x01, 0x02}

	t.Run("Fleet-hosted logo is downloaded and emitted as a path key", func(t *testing.T) {
		cmd, _ := newOrgLogoCommand(
			t,
			&orgLogoStub{MockClient: &MockClient{}, body: pngBody, contentType: "image/png"},
			fleet.OrgInfo{
				OrgName:             "ACME",
				OrgLogoURLDarkMode:  "https://fleet.example.com/api/latest/fleet/logo?mode=dark",
				OrgLogoURLLightMode: "", // no light logo
			},
		)

		orgInfo, err := cmd.generateOrgInfo()
		require.NoError(t, err)

		// Path key replaces the URL key for dark; light is left empty.
		assert.Equal(t, "./lib/org_logo/dark.png", orgInfo["org_logo_path_dark_mode"])
		_, hasDarkURL := orgInfo["org_logo_url_dark_mode"]
		assert.False(t, hasDarkURL, "Fleet-hosted dark URL should be removed in favor of the path key")

		// Bytes were queued for the on-disk export.
		assert.Equal(t, string(pngBody), cmd.FilesToWrite["lib/org_logo/dark.png"])
	})

	t.Run("SVG logo is exported with an .svg extension", func(t *testing.T) {
		svgBody := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 8 8"><rect width="8" height="8"/></svg>`)
		cmd, _ := newOrgLogoCommand(
			t,
			&orgLogoStub{MockClient: &MockClient{}, body: svgBody, contentType: "image/svg+xml"},
			fleet.OrgInfo{
				OrgName:            "ACME",
				OrgLogoURLDarkMode: "https://fleet.example.com/api/latest/fleet/logo?mode=dark",
			},
		)

		orgInfo, err := cmd.generateOrgInfo()
		require.NoError(t, err)

		assert.Equal(t, "./lib/org_logo/dark.svg", orgInfo["org_logo_path_dark_mode"])
		assert.Equal(t, string(svgBody), cmd.FilesToWrite["lib/org_logo/dark.svg"])
	})

	t.Run("external URLs are exported unchanged (existing customer configs)", func(t *testing.T) {
		stub := &orgLogoStub{
			MockClient: &MockClient{},
			err:        errors.New("GetOrgLogoContent should not be called for external URLs"),
		}
		cmd, _ := newOrgLogoCommand(t, stub, fleet.OrgInfo{
			OrgName:             "ACME",
			OrgLogoURLDarkMode:  "https://customer.example.com/dark.png",
			OrgLogoURLLightMode: "https://customer.example.com/light.png",
		})

		orgInfo, err := cmd.generateOrgInfo()
		require.NoError(t, err)

		assert.Equal(t, "https://customer.example.com/dark.png", orgInfo["org_logo_url_dark_mode"])
		assert.Equal(t, "https://customer.example.com/light.png", orgInfo["org_logo_url_light_mode"])
		_, hasDarkPath := orgInfo["org_logo_path_dark_mode"]
		_, hasLightPath := orgInfo["org_logo_path_light_mode"]
		assert.False(t, hasDarkPath)
		assert.False(t, hasLightPath)
		assert.Empty(t, cmd.FilesToWrite, "no logo files should be written for external URLs")
	})

	t.Run("404 from server prints a warning and keeps the URL", func(t *testing.T) {
		stub := &orgLogoStub{
			MockClient: &MockClient{},
			err:        &client.NotFoundErr{Msg: "no logo stored"},
		}
		// Sanity: the stub error is recognized as a not-found.
		require.True(t, service.IsNotFoundErr(stub.err))

		cmd, errBuf := newOrgLogoCommand(t, stub, fleet.OrgInfo{
			OrgName:            "ACME",
			OrgLogoURLDarkMode: "https://fleet.example.com/api/latest/fleet/logo?mode=dark",
		})

		orgInfo, err := cmd.generateOrgInfo()
		require.NoError(t, err, "404 must not abort the export")

		// URL is kept (the inconsistency is upstream — operator needs to investigate),
		// no path key is added, no bytes are queued for export.
		assert.Equal(t, "https://fleet.example.com/api/latest/fleet/logo?mode=dark", orgInfo["org_logo_url_dark_mode"])
		_, hasDarkPath := orgInfo["org_logo_path_dark_mode"]
		assert.False(t, hasDarkPath)
		assert.Empty(t, cmd.FilesToWrite)
		assert.Contains(t, errBuf.String(), "warning")
		assert.Contains(t, errBuf.String(), "dark")
	})
}

func TestOrgLogoExtFromContentType(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		contentType string
		wantExt     string
		wantErr     bool
	}{
		{contentType: "image/png", wantExt: ".png"},
		{contentType: "image/jpeg", wantExt: ".jpg"},
		{contentType: "image/webp", wantExt: ".webp"},
		{contentType: "image/svg+xml", wantExt: ".svg"},
		// The serving endpoint may append parameters to the header.
		{contentType: "image/svg+xml; charset=utf-8", wantExt: ".svg"},
		{contentType: "image/gif", wantErr: true},
		{contentType: "application/octet-stream", wantErr: true},
		{contentType: "", wantErr: true},
	} {
		t.Run(tc.contentType, func(t *testing.T) {
			ext, err := orgLogoExtFromContentType(tc.contentType)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantExt, ext)
		})
	}
}

func TestGeneratePoliciesPatchPolicyOrphanedFromFleetMaintainedApp(t *testing.T) {
	fleetClient := &MockClient{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)

	// The team patch policy (title ID 8) references a software installer whose
	// fleet_maintained_app_id was nulled when the app was removed from the
	// catalog (the FK is ON DELETE SET NULL). The installer is still present as
	// a custom package, so it appears in the software list with a zero
	// MaintainedAppID.
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(cli.NewApp(), nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]any),
		AppConfig:    appConfig,
		SoftwareList: map[uint]Software{
			8: {
				Packages: map[uint]SoftwarePackage{
					100: {Hash: "demoted-installer-hash"},
				},
				MaintainedAppID: 0,
			},
		},
	}

	_, err = cmd.generatePolicies(new(uint(1)), "some_team")
	require.Error(t, err)
	require.ErrorContains(t, err, "Team patch policy")
}

func TestGenerateProfilesFilenameCollision(t *testing.T) {
	// "Team Win" and "Team-Win" sanitize to the same file name, so each needs
	// its own file or one profile's contents would apply under both names
	fleetClient := &MockClient{WithCollidingProfileNames: true}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(cli.NewApp(), nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]any),
		AppConfig:    appConfig,
		ScriptList:   make(map[uint]string),
	}

	got, err := cmd.generateProfiles(new(uint(1)), "team-a")
	require.NoError(t, err)
	windows, ok := got["windows_profiles"].([]map[string]any)
	require.True(t, ok)
	require.Len(t, windows, 2)
	require.Equal(t, "../lib/team-a/profiles/team-win.xml", windows[0]["path"])
	require.Equal(t, "../lib/team-a/profiles/team-win-2.xml", windows[1]["path"])

	contentsByName := make(map[string]any, len(windows))
	for _, p := range windows {
		path, _ := p["path"].(string)
		name, _ := p["name"].(string)
		contentsByName[name] = cmd.FilesToWrite[strings.TrimPrefix(path, "../")]
	}
	require.Equal(t, map[string]any{
		"Team Win": "<xml>team win</xml>",
		"Team-Win": "<xml>team-win</xml>",
	}, contentsByName)
}

// MockClientCollidingFleets serves fleets whose names sanitize to the same file
// name as another fleet's ("Mac/Win" and "Macawin"), Unassigned's
// ("Un/ssigned"), a numbered one ("Un/ssigned-2"), or the no-team.yml that
// fleetctl gitops rejects ("No t?am"), each with a script of the same name and
// its own contents.
type MockClientCollidingFleets struct {
	MockClient
}

func (c *MockClientCollidingFleets) ListTeams(string) ([]fleet.Team, error) {
	// Not in ID order: the API doesn't promise one.
	return []fleet.Team{{ID: 5, Name: "Un/ssigned-2"}, {ID: 4, Name: "Mac/Win"}, {ID: 3, Name: "Macawin"}, {ID: 2, Name: "Un/ssigned"}, {ID: 1, Name: "No t?am"}}, nil
}

func (c *MockClientCollidingFleets) ListScripts(query string) ([]*fleet.Script, error) {
	for _, id := range []uint{1, 2, 3, 4, 5} {
		if query == fmt.Sprintf("fleet_id=%d", id) {
			return []*fleet.Script{{ID: 100 + id, TeamID: new(id), Name: "hello.sh"}}, nil
		}
	}
	return c.MockClient.ListScripts(query)
}

func (c *MockClientCollidingFleets) ListSoftwareTitles(query string) ([]fleet.SoftwareTitleListResult, error) {
	if strings.Contains(query, "fleet_id=0&") {
		return c.MockClient.ListSoftwareTitles(query)
	}
	return nil, nil
}

func (c *MockClientCollidingFleets) GetPolicies(teamID *uint) ([]*fleet.Policy, error) {
	if teamID != nil {
		return nil, nil
	}
	return c.MockClient.GetPolicies(teamID)
}

func (c *MockClientCollidingFleets) GetScriptContents(scriptID uint) ([]byte, error) {
	if scriptID > 100 {
		return fmt.Appendf(nil, "echo fleet %d", scriptID-100), nil
	}
	return c.MockClient.GetScriptContents(scriptID)
}

func runGenerateGitops(t *testing.T, client generateGitopsClient, flags map[string]string) string {
	t.Helper()
	flagSet := flag.NewFlagSet("test", flag.ContinueOnError)
	for name, value := range flags {
		flagSet.String(name, value, "")
	}
	buf := new(bytes.Buffer)
	err := createGenerateGitopsAction(client)(cli.NewContext(&cli.App{Name: "test", Usage: "test", Writer: buf, ErrWriter: buf}, flagSet, nil))
	require.NoError(t, err, buf.String())
	return buf.String()
}

// exportedFleets maps each fleets/*.yml file in dir to the fleet name it holds
// and the contents of the script it points at.
func exportedFleets(t *testing.T, dir string) map[string][2]string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "fleets", "*.yml"))
	require.NoError(t, err)
	got := make(map[string][2]string, len(files))
	for _, f := range files {
		b, err := os.ReadFile(f)
		require.NoError(t, err)
		var spec struct {
			Name     string `json:"name"`
			Controls struct {
				Scripts []struct {
					Path string `json:"path"`
				} `json:"scripts"`
			} `json:"controls"`
		}
		require.NoError(t, yaml.Unmarshal(b, &spec))
		var script string
		for _, s := range spec.Controls.Scripts {
			if filepath.Base(s.Path) == "hello.sh" {
				b, err := os.ReadFile(filepath.Join(dir, "fleets", s.Path))
				require.NoError(t, err)
				script = string(b)
			}
		}
		got[filepath.Base(f)] = [2]string{spec.Name, script}
	}
	return got
}

func TestGenerateGitopsFleetFilenameCollision(t *testing.T) {
	configureFMAManifestServer(t)
	client := &MockClientCollidingFleets{}

	dir := t.TempDir()
	runGenerateGitops(t, client, map[string]string{"dir": dir})
	require.Equal(t, map[string][2]string{
		"macawin.yml":      {"Macawin", "echo fleet 3"},
		"macawin-2.yml":    {"Mac/Win", "echo fleet 4"},
		"unassigned.yml":   {"Unassigned", ""},
		"unassigned-2.yml": {"Un/ssigned-2", "echo fleet 5"},
		"unassigned-3.yml": {"Un/ssigned", "echo fleet 2"},
		"no-team-2.yml":    {"No t?am", "echo fleet 1"},
	}, exportedFleets(t, dir))

	// --fleet takes the fleet's name, and exports it to the same file as the
	// full export does.
	dir = t.TempDir()
	runGenerateGitops(t, client, map[string]string{"dir": dir, "fleet": "Mac/Win"})
	require.Equal(t, map[string][2]string{"macawin-2.yml": {"Mac/Win", "echo fleet 4"}}, exportedFleets(t, dir))
	dir = t.TempDir()
	runGenerateGitops(t, client, map[string]string{"dir": dir, "fleet": "Un/ssigned"})
	require.Equal(t, map[string][2]string{"unassigned-3.yml": {"Un/ssigned", "echo fleet 2"}}, exportedFleets(t, dir))

	for selected, want := range map[string]string{
		"Mac/Win":    "Mac/Win\n",
		"Macawin":    "Macawin\n",
		"macawin-2":  "Mac/Win\n",
		"Un/ssigned": "Un/ssigned\n",
		"unassigned": "Unassigned\n",
		"no t?am":    "No t?am\n",
		"MAC/WIN":    "Mac/Win\n",
		"un/ssigned": "Un/ssigned\n",
	} {
		require.Equal(t, want, runGenerateGitops(t, client, map[string]string{"fleet": selected, "key": "name"}), "--fleet %q", selected)
	}
}

// MockClientVPPLocation serves the same three App Store titles for every fleet
// and the VPP tokens set on the struct.
type MockClientVPPLocation struct {
	MockClient
	tokens []*fleet.VPPTokenDB
}

func (c *MockClientVPPLocation) GetVPPTokens() ([]*fleet.VPPTokenDB, error) {
	return c.tokens, nil
}

func (c *MockClientVPPLocation) ListSoftwareTitles(string) ([]fleet.SoftwareTitleListResult, error) {
	return []fleet.SoftwareTitleListResult{
		{ID: 30, Name: "iOS App", HashSHA256: new("h30"), AppStoreApps: []fleet.AppStoreAppListItem{{AppStoreID: "30", Platform: fleet.IOSPlatform}}},
		{ID: 31, Name: "Versioned App", HashSHA256: new("h31"), AppStoreApps: []fleet.AppStoreAppListItem{{AppStoreID: "31", Platform: fleet.IOSPlatform}}},
		{ID: 32, Name: "Android App", HashSHA256: new("h32"), AppStoreApps: []fleet.AppStoreAppListItem{{AppStoreID: "32", Platform: fleet.AndroidPlatform}}},
	}, nil
}

func (c *MockClientVPPLocation) GetSetupExperienceSoftware(string, uint) ([]fleet.SoftwareTitleListResult, error) {
	return nil, nil
}

func (c *MockClientVPPLocation) GetSoftwareTitleByID(id uint, _ *uint) (*fleet.SoftwareTitle, error) {
	tok := &fleet.VPPTokenSummary{ID: 1, Location: "Acme US"}
	switch id {
	case 30:
		return &fleet.SoftwareTitle{ID: id, AppStoreApps: []*fleet.VPPAppStoreApp{{VersionName: fleet.DefaultAppStoreAppVersionName, AdamID: "30", Platform: fleet.IOSPlatform, VPPToken: tok}}}, nil
	case 31:
		tok = &fleet.VPPTokenSummary{ID: 2, Location: "Acme Japan"}
		return &fleet.SoftwareTitle{ID: id, AppStoreApps: []*fleet.VPPAppStoreApp{
			{VersionName: "Production", AdamID: "31", Platform: fleet.IOSPlatform, VPPToken: tok},
			{VersionName: "Test", AdamID: "31", Platform: fleet.IOSPlatform, VPPToken: tok},
		}}, nil
	case 32:
		return &fleet.SoftwareTitle{ID: id, AppStoreApps: []*fleet.VPPAppStoreApp{{VersionName: fleet.DefaultAppStoreAppVersionName, AdamID: "32", Platform: fleet.AndroidPlatform, VPPToken: tok}}}, nil
	}
	return nil, errors.New("unknown title")
}

func TestGenerateSoftwareVPPLocation(t *testing.T) {
	forTeams := func(ids ...uint) []fleet.TeamTuple {
		tuples := make([]fleet.TeamTuple, 0, len(ids))
		for _, id := range ids {
			tuples = append(tuples, fleet.TeamTuple{ID: id, Name: fmt.Sprintf("fleet %d", id)})
		}
		return tuples
	}
	allFleets := []fleet.TeamTuple{}

	cases := []struct {
		name         string
		teamID       uint
		tokens       []*fleet.VPPTokenDB
		wantLocation map[string]string // by app_store_id
	}{
		{
			name:         "two tokens on the fleet",
			teamID:       1,
			tokens:       []*fleet.VPPTokenDB{{ID: 1, Teams: forTeams(1)}, {ID: 2, Teams: forTeams(1, 2)}},
			wantLocation: map[string]string{"30": "Acme US", "31": "Acme Japan"},
		},
		{
			name:   "one token on the fleet",
			teamID: 1,
			tokens: []*fleet.VPPTokenDB{{ID: 1, Teams: forTeams(1)}, {ID: 2, Teams: forTeams(2)}},
		},
		{
			name:         "All fleets token plus a fleet token",
			teamID:       1,
			tokens:       []*fleet.VPPTokenDB{{ID: 1, Teams: allFleets}, {ID: 2, Teams: forTeams(1)}},
			wantLocation: map[string]string{"30": "Acme US", "31": "Acme Japan"},
		},
		{
			name:         "Unassigned fleet",
			teamID:       0,
			tokens:       []*fleet.VPPTokenDB{{ID: 1, Teams: forTeams(0)}, {ID: 2, Teams: allFleets}},
			wantLocation: map[string]string{"30": "Acme US", "31": "Acme Japan"},
		},
		{
			name:   "unassigned tokens don't count",
			teamID: 1,
			tokens: []*fleet.VPPTokenDB{{ID: 1, Teams: forTeams(1)}, {ID: 2}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fleetClient := &MockClientVPPLocation{tokens: tc.tokens}
			appConfig, err := fleetClient.GetAppConfig()
			require.NoError(t, err)
			cmd := &GenerateGitopsCommand{
				Client:       fleetClient,
				CLI:          cli.NewContext(cli.NewApp(), nil, nil),
				Messages:     Messages{},
				FilesToWrite: make(map[string]any),
				AppConfig:    appConfig,
				SoftwareList: make(map[uint]Software),
				ScriptList:   make(map[uint]string),
			}

			res, err := cmd.generateSoftware("team.yml", tc.teamID, "some-team", false)
			require.NoError(t, err)
			apps, ok := res["app_store_apps"].([]map[string]any)
			require.True(t, ok)
			require.Len(t, apps, 3)

			for _, app := range apps {
				id := app["app_store_id"].(string)
				if want, ok := tc.wantLocation[id]; ok {
					assert.Equal(t, want, app["location"], id)
				} else {
					assert.NotContains(t, app, "location", id)
				}
				for _, v := range versionsOf(app) {
					assert.NotContains(t, v, "location", "location belongs on the app, not its versions")
				}
			}
			if len(tc.wantLocation) > 0 {
				assert.Len(t, versionsOf(apps[1]), 2, "the versioned app keeps its versions")
			}
		})
	}

	t.Run("older server without vpp_token", func(t *testing.T) {
		fleetClient := &MockClientVPPLocation{tokens: []*fleet.VPPTokenDB{{ID: 1, Teams: allFleets}, {ID: 2, Teams: allFleets}}}
		appConfig, err := fleetClient.GetAppConfig()
		require.NoError(t, err)
		cmd := &GenerateGitopsCommand{
			Client:       &noVPPTokenClient{fleetClient},
			CLI:          cli.NewContext(cli.NewApp(), nil, nil),
			Messages:     Messages{},
			FilesToWrite: make(map[string]any),
			AppConfig:    appConfig,
			SoftwareList: make(map[uint]Software),
			ScriptList:   make(map[uint]string),
		}
		res, err := cmd.generateSoftware("team.yml", 1, "some-team", false)
		require.NoError(t, err)
		for _, app := range res["app_store_apps"].([]map[string]any) {
			assert.NotContains(t, app, "location")
		}
	})
}

func versionsOf(app map[string]any) []map[string]any {
	v, _ := app["versions"].([]map[string]any)
	return v
}

// noVPPTokenClient drops vpp_token from titles, like a server that predates it.
type noVPPTokenClient struct {
	*MockClientVPPLocation
}

func (c *noVPPTokenClient) GetSoftwareTitleByID(id uint, teamID *uint) (*fleet.SoftwareTitle, error) {
	title, err := c.MockClientVPPLocation.GetSoftwareTitleByID(id, teamID)
	if err != nil {
		return nil, err
	}
	for i := range title.AppStoreApps {
		title.AppStoreApps[i].VPPToken = nil
	}
	return title, nil
}

// Omitting enable_profile_validation means true, so a false must be exported on every tier
// or applying the generated files would turn validation back on.
func TestGenerateGitopsEnableProfileValidationFalse(t *testing.T) {
	for _, free := range []bool{true, false} {
		t.Run(fmt.Sprintf("free=%t", free), func(t *testing.T) {
			client := &MockClient{IsFree: free}
			appConfig, err := client.GetAppConfig()
			require.NoError(t, err)
			appConfig.MDM.EnableProfileValidation = false
			cmd := &GenerateGitopsCommand{
				Client:       client,
				CLI:          cli.NewContext(cli.NewApp(), nil, nil),
				Messages:     Messages{},
				FilesToWrite: make(map[string]any),
				AppConfig:    appConfig,
				ScriptList:   make(map[uint]string),
			}
			controls, err := cmd.generateControls(nil, "", &fleet.TeamMDM{})
			require.NoError(t, err)
			require.Equal(t, false, controls["enable_profile_validation"])
		})
	}
}

// only_allow_android_zero_touch_enrollment is a Premium, global-only control.
func TestGenerateGitopsOnlyAllowAndroidZeroTouchEnrollment(t *testing.T) {
	newCmd := func(t *testing.T, free bool) *GenerateGitopsCommand {
		client := &MockClient{IsFree: free}
		appConfig, err := client.GetAppConfig()
		require.NoError(t, err)
		appConfig.MDM.OnlyAllowAndroidZeroTouchEnrollment = true
		return &GenerateGitopsCommand{
			Client:       client,
			CLI:          cli.NewContext(cli.NewApp(), nil, nil),
			Messages:     Messages{},
			FilesToWrite: make(map[string]any),
			AppConfig:    appConfig,
			ScriptList:   make(map[uint]string),
		}
	}

	t.Run("premium global controls", func(t *testing.T) {
		controls, err := newCmd(t, false).generateControls(nil, "", &fleet.TeamMDM{})
		require.NoError(t, err)
		require.Equal(t, true, controls["only_allow_android_zero_touch_enrollment"])
	})

	t.Run("premium fleet controls", func(t *testing.T) {
		controls, err := newCmd(t, false).generateControls(new(uint(1)), "Workstations", &fleet.TeamMDM{})
		require.NoError(t, err)
		require.NotContains(t, controls, "only_allow_android_zero_touch_enrollment")
	})

	t.Run("free", func(t *testing.T) {
		controls, err := newCmd(t, true).generateControls(nil, "", &fleet.TeamMDM{})
		require.NoError(t, err)
		require.NotContains(t, controls, "only_allow_android_zero_touch_enrollment")
	})
}

func TestGenerateSMTPSettingsPassword(t *testing.T) {
	cmd := &GenerateGitopsCommand{}

	settings := cmd.generateSMTPSettings(&fleet.SMTPSettings{SMTPServer: "smtp.example.com", SMTPPassword: fleet.MaskedPassword})
	require.Len(t, cmd.Comments, 1)
	require.Equal(t, cmd.Comments[0].Token, settings["password"])
	require.Equal(t, []SecretWarning{{Filename: "default.yml", Key: "smtp_settings.password"}}, cmd.Messages.SecretWarnings)
	require.NotContains(t, settings, "configured")

	cmd = &GenerateGitopsCommand{}
	settings = cmd.generateSMTPSettings(&fleet.SMTPSettings{SMTPServer: "smtp.example.com"})
	require.Empty(t, settings["password"])
	require.Empty(t, cmd.Comments)
	require.Empty(t, cmd.Messages.SecretWarnings)
}

func TestGenerateGitopsKeyResolvesComments(t *testing.T) {
	configureFMAManifestServer(t)
	action := createGenerateGitopsAction(&MockClient{})
	buf := new(bytes.Buffer)
	flagSet := flag.NewFlagSet("test", flag.ContinueOnError)
	flagSet.String("key", "org_settings.certificate_authorities.custom_est_proxy", "")

	err := action(cli.NewContext(&cli.App{Name: "test", Usage: "test", Writer: buf, ErrWriter: buf}, flagSet, nil))
	require.NoError(t, err, buf.String())
	require.Contains(t, buf.String(), "password: # TODO: Add your EST password here")
	require.NotContains(t, buf.String(), "GITOPS_COMMENT")
}

type MockClientStoreVersionCollision struct {
	MockClient
}

func (c *MockClientStoreVersionCollision) ListSoftwareTitles(string) ([]fleet.SoftwareTitleListResult, error) {
	return []fleet.SoftwareTitleListResult{
		{ID: 50, Name: "Example", AppStoreApps: []fleet.AppStoreAppListItem{{AppStoreID: "9NBLGGH4NNS1", Platform: fleet.WindowsPlatform}}},
	}, nil
}

func (c *MockClientStoreVersionCollision) GetSetupExperienceSoftware(string, uint) ([]fleet.SoftwareTitleListResult, error) {
	return nil, nil
}

func (c *MockClientStoreVersionCollision) GetSoftwareTitleByID(id uint, _ *uint) (*fleet.SoftwareTitle, error) {
	version := func(vppAppsTeamsID uint, name string) *fleet.VPPAppStoreApp {
		return &fleet.VPPAppStoreApp{
			AdamID:         "9NBLGGH4NNS1",
			Platform:       fleet.WindowsPlatform,
			VPPAppsTeamsID: vppAppsTeamsID,
			VersionName:    name,
			InstallScript:  new("install " + name),
		}
	}
	return &fleet.SoftwareTitle{ID: id, AppStoreApps: []*fleet.VPPAppStoreApp{
		version(1, "stablea-3"),
		version(2, "Stable/"),
		version(3, "stablea"),
	}}, nil
}

func TestGenerateSoftwareStoreVersionFilenameCollision(t *testing.T) {
	fleetClient := &MockClientStoreVersionCollision{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(cli.NewApp(), nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]any),
		AppConfig:    appConfig,
		SoftwareList: make(map[uint]Software),
		ScriptList:   make(map[uint]string),
	}

	res, err := cmd.generateSoftware("team.yml", 1, "some-team", false)
	require.NoError(t, err)
	apps := res["app_store_apps"].([]map[string]any)
	require.Len(t, apps, 1)
	versions := versionsOf(apps[0])
	require.Len(t, versions, 3)

	paths := make(map[string]struct{}, len(versions))
	for _, v := range versions {
		path := v["install_script"].(map[string]any)["path"].(string)
		paths[path] = struct{}{}
		fileName := strings.TrimPrefix(path, "../")
		assert.Equal(t, "install "+v["name"].(string), cmd.FilesToWrite[fileName], v["name"])
	}
	assert.Len(t, paths, 3, "each version writes its own script file")
}

func TestGenerateSoftwareForValidationStorePlatform(t *testing.T) {
	fleetClient := &MockClientStoreVersionCollision{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)

	spec, _, vppApps, err := generateSoftwareForValidation(fleetClient, appConfig, 1)
	require.NoError(t, err)
	apps := spec["app_store_apps"].([]map[string]any)
	require.Len(t, apps, 1)
	// gitops validation rejects a Store ID without a platform
	assert.Equal(t, fleet.WindowsPlatform, apps[0]["platform"])
	require.Len(t, vppApps, 1)
	assert.Equal(t, fleet.WindowsPlatform, vppApps[0].Platform)
}

type MockClientStoreNameCollision struct {
	MockClient
}

func (c *MockClientStoreNameCollision) ListSoftwareTitles(string) ([]fleet.SoftwareTitleListResult, error) {
	return []fleet.SoftwareTitleListResult{
		{ID: 60, Name: "Zoom", HashSHA256: new("zoom-hash"), Packages: []fleet.SoftwarePackageListItem{{Name: "zoom.msi", Platform: "windows"}}},
		{ID: 61, Name: "Zoom", AppStoreApps: []fleet.AppStoreAppListItem{{AppStoreID: "XP99J3KP4XZ4VV", Platform: fleet.WindowsPlatform}}},
		{ID: 62, Name: "Zoom", AppStoreApps: []fleet.AppStoreAppListItem{{AppStoreID: "9WZDNCRFJ3TJ", Platform: fleet.WindowsPlatform}}},
	}, nil
}

func (c *MockClientStoreNameCollision) GetSetupExperienceSoftware(string, uint) ([]fleet.SoftwareTitleListResult, error) {
	return nil, nil
}

func (c *MockClientStoreNameCollision) GetSoftwareTitleByID(id uint, _ *uint) (*fleet.SoftwareTitle, error) {
	store := func(adamID string) *fleet.SoftwareTitle {
		return &fleet.SoftwareTitle{ID: id, AppStoreApps: []*fleet.VPPAppStoreApp{{
			AdamID:        adamID,
			Platform:      fleet.WindowsPlatform,
			VersionName:   fleet.DefaultAppStoreAppVersionName,
			InstallScript: new("store install " + adamID),
		}}}
	}
	switch id {
	case 60:
		return &fleet.SoftwareTitle{ID: id, Packages: []fleet.SoftwareInstaller{{
			Name:          "zoom.msi",
			Platform:      "windows",
			InstallScript: "package install",
		}}}, nil
	case 61:
		return store("XP99J3KP4XZ4VV"), nil
	case 62:
		return store("9WZDNCRFJ3TJ"), nil
	}
	return nil, errors.New("unknown title")
}

func TestGenerateSoftwareStoreTitleNameCollision(t *testing.T) {
	fleetClient := &MockClientStoreNameCollision{}
	appConfig, err := fleetClient.GetAppConfig()
	require.NoError(t, err)
	cmd := &GenerateGitopsCommand{
		Client:       fleetClient,
		CLI:          cli.NewContext(cli.NewApp(), nil, nil),
		Messages:     Messages{},
		FilesToWrite: make(map[string]any),
		AppConfig:    appConfig,
		SoftwareList: make(map[uint]Software),
		ScriptList:   make(map[uint]string),
	}

	res, err := cmd.generateSoftware("team.yml", 1, "some-team", false)
	require.NoError(t, err)

	assert.Equal(t, map[string]any{
		"lib/some-team/scripts/zoom-windows-install.ps1":                  "package install",
		"lib/some-team/scripts/zoom-windows-2-xp99j3kp4xz4vv-install.ps1": "store install XP99J3KP4XZ4VV",
		"lib/some-team/scripts/zoom-windows-3-9wzdncrfj3tj-install.ps1":   "store install 9WZDNCRFJ3TJ",
	}, cmd.FilesToWrite)

	apps := res["app_store_apps"].([]map[string]any)
	require.Len(t, apps, 2)
	assert.Equal(t, "../lib/some-team/scripts/zoom-windows-2-xp99j3kp4xz4vv-install.ps1", apps[0]["install_script"].(map[string]any)["path"])
	assert.Equal(t, "../lib/some-team/scripts/zoom-windows-3-9wzdncrfj3tj-install.ps1", apps[1]["install_script"].(map[string]any)["path"])
}
