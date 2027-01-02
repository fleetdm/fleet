package spec

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/file"
	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/pkg/removednames"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/ghodss/yaml"
	"github.com/hashicorp/go-multierror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// yamlToRawJSON converts a YAML string into the map[string]json.RawMessage that parse functions expect.
func yamlToRawJSON(t *testing.T, yamlStr string) map[string]json.RawMessage {
	t.Helper()
	j, err := yaml.YAMLToJSON([]byte(yamlStr))
	require.NoError(t, err)
	var top map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(j, &top))
	return top
}

var topLevelOptions = map[string]string{
	"controls":      "controls:",
	"reports":       "reports:",
	"policies":      "policies:",
	"agent_options": "agent_options:",
	"org_settings": `
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: Test Org
  secrets:
`,
}

var teamLevelOptions = map[string]string{
	"controls":      "controls:",
	"reports":       "reports:",
	"policies":      "policies:",
	"agent_options": "agent_options:",
	"name":          "name: TeamName",
	"settings": `
settings:
  secrets:
`,
}

func createTempFile(t *testing.T, pattern, contents string) (filePath string, baseDir string) {
	tmpFile, err := os.CreateTemp(t.TempDir(), pattern)
	require.NoError(t, err)
	_, err = tmpFile.WriteString(contents)
	require.NoError(t, err)
	require.NoError(t, tmpFile.Close())
	return tmpFile.Name(), filepath.Dir(tmpFile.Name())
}

func removedNoTeamFileMessage(t *testing.T) string {
	entry, ok := removednames.Find(removednames.KindFileName, "no-team.yml", "")
	require.True(t, ok)
	return entry.Message()
}

func removedNoTeamNameMessage(t *testing.T) string {
	entry, ok := removednames.Find(removednames.KindYAMLValue, "name: No team", "")
	require.True(t, ok)
	return entry.Message()
}

func createNamedFileOnTempDir(t *testing.T, name string, contents string) (filePath string, baseDir string) {
	tmpFilePath := filepath.Join(t.TempDir(), name)
	tmpFile, err := os.Create(tmpFilePath)
	require.NoError(t, err)
	_, err = tmpFile.WriteString(contents)
	require.NoError(t, err)
	require.NoError(t, tmpFile.Close())
	return tmpFile.Name(), filepath.Dir(tmpFile.Name())
}

func gitOpsFromString(t *testing.T, s string) (*GitOps, error) {
	return gitOpsFromStringInDir(t, t.TempDir(), s)
}

// parseGitOpsFile parses a GitOps file that can reference the files in baseDir.
func parseGitOpsFile(filePath, baseDir string, appConfig *fleet.EnrichedAppConfig, logFn Logf) (*GitOps, error) {
	return GitOpsFromFile(filePath, baseDir, appConfig, logFn, GitOpsOptions{RootDir: baseDir})
}

// gitOpsFromStringInDir parses s from a file in dir, for configs that reference other files there.
func gitOpsFromStringInDir(t *testing.T, dir, s string) (*GitOps, error) {
	path := filepath.Join(dir, "gitops.yml")
	require.NoError(t, os.WriteFile(path, []byte(s), 0o644))
	return parseGitOpsFile(path, dir, nil, nopLogf)
}

// testPathResolver returns a resolver that confines paths to root.
func testPathResolver(t *testing.T, root string) *pathResolver {
	resolver, err := newPathResolver(root, "test.yml")
	require.NoError(t, err)
	return resolver
}

func nopLogf(_ string, _ ...interface{}) {
}

func premiumAppConfig() *fleet.EnrichedAppConfig {
	ac := &fleet.EnrichedAppConfig{}
	ac.License = &fleet.LicenseInfo{Tier: fleet.TierPremium}
	return ac
}

func TestNormalizeMDMSSOConfig(t *testing.T) {
	t.Parallel()

	orgSettings := map[string]any{
		"mdm": map[string]any{
			"end_user_authentication": map[string]any{
				"idp_name":     "  Example IdP\n\r",
				"entity_id":    "  https://idp.example.com/entity  ",
				"metadata":     "  <xml>metadata</xml>  ",
				"metadata_url": "  https://idp.example.com/metadata  ",
			},
		},
	}

	got := normalizeMDMSSOConfig(orgSettings, nil)
	require.Nil(t, got)

	eua := orgSettings["mdm"].(map[string]any)["end_user_authentication"].(map[string]any)
	assert.Equal(t, "Example IdP", eua["idp_name"])
	assert.Equal(t, "https://idp.example.com/entity", eua["entity_id"])
	assert.Equal(t, "<xml>metadata</xml>", eua["metadata"])
	assert.Equal(t, "https://idp.example.com/metadata", eua["metadata_url"])
}

func TestValidGitOpsYaml(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		environment map[string]string
		filePath    string
		isTeam      bool
	}{
		"global_config_no_paths": {
			environment: map[string]string{
				"FLEET_SECRET_FLEET_SECRET_": "fleet_secret",
				"FLEET_SECRET_NAME":          "secret_name",
				"FLEET_SECRET_LENGTH":        "10",
				"FLEET_SECRET_BANANA":        "bread",
			},
			filePath: "testdata/global_config_no_paths.yml",
		},
		"global_config_with_paths": {
			environment: map[string]string{
				"LINUX_OS":                      "linux",
				"DISTRIBUTED_DENYLIST_DURATION": "0",
				"ORG_NAME":                      "Fleet Device Management",
				"FLEET_SECRET_FLEET_SECRET_":    "fleet_secret",
				"FLEET_SECRET_NAME":             "secret_name",
				"FLEET_SECRET_LENGTH":           "10",
				"FLEET_SECRET_BANANA":           "bread",
			},
			filePath: "testdata/global_config.yml",
		},
		"team_config_no_paths": {
			environment: map[string]string{
				"FLEET_SECRET_FLEET_SECRET_": "fleet_secret",
				"FLEET_SECRET_NAME":          "secret_name",
				"FLEET_SECRET_LENGTH":        "10",
				"FLEET_SECRET_BANANA":        "bread",
				"FLEET_SECRET_CLEMENTINE":    "not-an-orange",
				"FLEET_SECRET_DURIAN":        "fruity", // not used
				"FLEET_SECRET_EGGPLANT":      "parmesan",
			},
			filePath: "testdata/team_config_no_paths.yml",
			isTeam:   true,
		},
		"team_config_with_paths": {
			environment: map[string]string{
				"POLICY":                          "policy",
				"LINUX_OS":                        "linux",
				"DISTRIBUTED_DENYLIST_DURATION":   "0",
				"ENABLE_FAILING_POLICIES_WEBHOOK": "true",
				"FLEET_SECRET_FLEET_SECRET_":      "fleet_secret",
				"FLEET_SECRET_NAME":               "secret_name",
				"FLEET_SECRET_LENGTH":             "10",
				"FLEET_SECRET_BANANA":             "bread",
				"FLEET_SECRET_CLEMENTINE":         "not-an-orange",
				"FLEET_SECRET_DURIAN":             "fruity", // not used
				"FLEET_SECRET_EGGPLANT":           "parmesan",
			},
			filePath: "testdata/team_config.yml",
			isTeam:   true,
		},
		"team_config_with_paths_and_only_sha256": {
			environment: map[string]string{
				"POLICY":                          "policy",
				"LINUX_OS":                        "linux",
				"DISTRIBUTED_DENYLIST_DURATION":   "0",
				"ENABLE_FAILING_POLICIES_WEBHOOK": "true",
				"FLEET_SECRET_FLEET_SECRET_":      "fleet_secret",
				"FLEET_SECRET_NAME":               "secret_name",
				"FLEET_SECRET_LENGTH":             "10",
				"FLEET_SECRET_BANANA":             "bread",
				"FLEET_SECRET_CLEMENTINE":         "not-an-orange",
				"FLEET_SECRET_DURIAN":             "fruity", // not used
				"FLEET_SECRET_EGGPLANT":           "parmesan",
			},
			filePath: "testdata/team_config_only_sha256.yml",
			isTeam:   true,
		},
	}

	for name, test := range tests {
		test := test
		name := name
		t.Run(
			name, func(t *testing.T) {
				if len(test.environment) > 0 {
					for k, v := range test.environment {
						os.Setenv(k, v)
					}
					t.Cleanup(func() {
						for k := range test.environment {
							os.Unsetenv(k)
						}
					})
				}

				var appConfig *fleet.EnrichedAppConfig
				if test.isTeam {
					appConfig = &fleet.EnrichedAppConfig{}
					appConfig.License = &fleet.LicenseInfo{
						Tier: fleet.TierPremium,
					}
				}

				gitops, err := parseGitOpsFile(test.filePath, "./testdata", appConfig, nopLogf)
				require.NoError(t, err)

				if test.isTeam {
					// Check team settings
					assert.Equal(t, "Team1", *gitops.TeamName)
					assert.Contains(t, gitops.TeamSettings, "webhook_settings")
					webhookSettings, ok := gitops.TeamSettings["webhook_settings"].(map[string]interface{})
					assert.True(t, ok, "webhook_settings not found")
					assert.Contains(t, webhookSettings, "failing_policies_webhook")
					failingPoliciesWebhook, ok := webhookSettings["failing_policies_webhook"].(map[string]interface{})
					assert.True(t, ok, "webhook_settings not found")
					assert.Contains(t, failingPoliciesWebhook, "enable_failing_policies_webhook")
					enableFailingPoliciesWebhook, ok := failingPoliciesWebhook["enable_failing_policies_webhook"].(bool)
					assert.True(t, ok)
					assert.True(t, enableFailingPoliciesWebhook)
					assert.Contains(t, gitops.TeamSettings, "host_expiry_settings")
					assert.Contains(t, gitops.TeamSettings, "features")
					assert.Contains(t, gitops.TeamSettings, "secrets")
					secrets, ok := gitops.TeamSettings["secrets"]
					assert.True(t, ok, "secrets not found")
					require.Len(t, secrets.([]*fleet.EnrollSecret), 2)
					assert.Equal(t, "SampleSecret123", secrets.([]*fleet.EnrollSecret)[0].Secret)
					assert.Equal(t, "ABC", secrets.([]*fleet.EnrollSecret)[1].Secret)
					require.Len(t, gitops.Software.Packages, 2)
					require.Len(t, gitops.FleetSecrets, 6)
					for _, pkg := range gitops.Software.Packages {
						if strings.Contains(pkg.URL, "MicrosoftTeams") {
							assert.Equal(t, "testdata/lib/uninstall.sh", pkg.UninstallScript.Path)
							assert.Contains(t, pkg.LabelsIncludeAny, "a")
							assert.Contains(t, pkg.Categories.Value, "Communication")
							assert.Empty(t, pkg.LabelsExcludeAny)
							assert.Empty(t, pkg.LabelsIncludeAll)
						} else {
							assert.Empty(t, pkg.UninstallScript.Path)
							assert.Contains(t, pkg.LabelsExcludeAny, "a")
							assert.Empty(t, pkg.LabelsIncludeAny)
							assert.Empty(t, pkg.LabelsIncludeAll)
						}
					}
					require.Len(t, gitops.Software.FleetMaintainedApps, 2)
					for _, fma := range gitops.Software.FleetMaintainedApps {
						switch fma.Slug {
						case "slack/darwin":
							require.ElementsMatch(t, fma.Categories.Value, []string{"Productivity", "Communication"})
							require.Equal(t, "4.47.65", fma.Version)
							require.Empty(t, fma.PreInstallQuery)
							require.Empty(t, fma.PostInstallScript)
							require.Empty(t, fma.InstallScript)
							require.Empty(t, fma.UninstallScript)
						case "box-drive/windows":
							require.ElementsMatch(t, fma.Categories.Value, []string{"Productivity", "Developer tools"})
							require.Empty(t, fma.Version)
							require.NotEmpty(t, fma.PreInstallQuery)
							require.NotEmpty(t, fma.PostInstallScript)
							require.NotEmpty(t, fma.InstallScript)
							require.NotEmpty(t, fma.UninstallScript)
						default:
							assert.FailNow(t, "unexpected slug found in gitops file", "slug: %s", fma.Slug)
						}
					}
				} else {
					// Check org settings
					serverSettings, ok := gitops.OrgSettings["server_settings"]
					assert.True(t, ok, "server_settings not found")
					assert.Equal(t, "https://fleet.example.com", serverSettings.(map[string]any)["server_url"])
					assert.EqualValues(t, 2000, serverSettings.(map[string]any)["report_cap"])
					assert.Contains(t, gitops.OrgSettings, "org_info")
					orgInfo, ok := gitops.OrgSettings["org_info"].(map[string]any)
					assert.True(t, ok)
					assert.Equal(t, "Fleet Device Management", orgInfo["org_name"])
					assert.Contains(t, gitops.OrgSettings, "smtp_settings")
					assert.Contains(t, gitops.OrgSettings, "sso_settings")
					assert.Contains(t, gitops.OrgSettings, "integrations")
					assert.Contains(t, gitops.OrgSettings, "mdm")
					assert.Contains(t, gitops.OrgSettings, "webhook_settings")
					assert.Contains(t, gitops.OrgSettings, "fleet_desktop")
					assert.Contains(t, gitops.OrgSettings, "host_expiry_settings")
					assert.Contains(t, gitops.OrgSettings, "activity_expiry_settings")
					assert.Contains(t, gitops.OrgSettings, "features")
					assert.Contains(t, gitops.OrgSettings, "vulnerability_settings")
					assert.Contains(t, gitops.OrgSettings, "secrets")
					secrets, ok := gitops.OrgSettings["secrets"]
					assert.True(t, ok, "secrets not found")
					require.Len(t, secrets.([]*fleet.EnrollSecret), 2)
					assert.Equal(t, "SampleSecret123", secrets.([]*fleet.EnrollSecret)[0].Secret)
					assert.Equal(t, "ABC", secrets.([]*fleet.EnrollSecret)[1].Secret)
					activityExpirySettings, ok := gitops.OrgSettings["activity_expiry_settings"].(map[string]interface{})
					require.True(t, ok)
					activityExpiryEnabled, ok := activityExpirySettings["activity_expiry_enabled"].(bool)
					require.True(t, ok)
					require.True(t, activityExpiryEnabled)
					activityExpiryWindow, ok := activityExpirySettings["activity_expiry_window"].(float64)
					require.True(t, ok)
					require.Equal(t, 30, int(activityExpiryWindow))
					require.Len(t, gitops.FleetSecrets, 4)

					// Check labels
					require.Len(t, gitops.Labels, 2)
					assert.Equal(t, "Global label numero uno", gitops.Labels[0].Name)
					assert.Equal(t, "Global label numero dos", gitops.Labels[1].Name)
					assert.Equal(t, "SELECT 1 FROM osquery_info", gitops.Labels[0].Query)
					require.Len(t, gitops.Labels[1].Hosts, 2)
					assert.Equal(t, "host1", gitops.Labels[1].Hosts[0])
					assert.Equal(t, "2", gitops.Labels[1].Hosts[1])

				}

				// Check controls
				_, ok := gitops.Controls.MacOSSettings.(fleet.GitOpsMacOSSettings)
				assert.True(t, ok, "macos_settings not found")
				_, ok = gitops.Controls.WindowsSettings.(fleet.GitOpsWindowsSettings)
				assert.True(t, ok, "windows_settings not found")
				_, ok = gitops.Controls.EnableDiskEncryption.(bool)
				assert.True(t, ok, "enable_disk_encryption not found")
				_, ok = gitops.Controls.EnableRecoveryLockPassword.(bool)
				assert.True(t, ok, "macos_recovery_lock_password_enabled not found")
				_, ok = gitops.Controls.MacOSMigration.(map[string]interface{})
				assert.True(t, ok, "macos_migration not found")
				assert.NotNil(t, gitops.Controls.MacOSSetup, "setup_experience not found")
				_, ok = gitops.Controls.MacOSUpdates.(map[string]interface{})
				assert.True(t, ok, "macos_updates not found")
				_, ok = gitops.Controls.IOSUpdates.(map[string]interface{})
				assert.True(t, ok, "ios_updates not found")
				_, ok = gitops.Controls.IPadOSUpdates.(map[string]interface{})
				assert.True(t, ok, "ipados_updates not found")
				_, ok = gitops.Controls.WindowsEnabledAndConfigured.(bool)
				assert.True(t, ok, "windows_mdm_enabled not found")
				_, ok = gitops.Controls.WindowsMigrationEnabled.(bool)
				assert.True(t, ok, "windows_mdm_migration_enabled not found")
				_, ok = gitops.Controls.EnableTurnOnWindowsMDMManually.(bool)
				assert.True(t, ok, "enable_turn_on_windows_mdm_manually not found")
				_, ok = gitops.Controls.WindowsEntraTenantIDs.([]any)
				assert.True(t, ok, "windows_entra_tenant_ids not found")
				_, ok = gitops.Controls.WindowsEntraClientIDs.([]any)
				assert.True(t, ok, "windows_entra_client_ids not found")
				_, ok = gitops.Controls.WindowsUpdates.(map[string]interface{})
				assert.True(t, ok, "windows_updates not found")
				_, ok = gitops.Controls.AppleRequireHardwareAttestation.(bool)
				assert.True(t, ok, "apple_require_hardware_attestation not found")
				_, ok = gitops.Controls.OnlyAllowAppleBusinessEnrollment.(bool)
				assert.True(t, ok, "only_allow_apple_business_enrollment not found")
				assert.Equal(t, "fleet_secret", gitops.FleetSecrets["FLEET_SECRET_FLEET_SECRET_"])
				assert.Equal(t, "secret_name", gitops.FleetSecrets["FLEET_SECRET_NAME"])
				assert.Equal(t, "10", gitops.FleetSecrets["FLEET_SECRET_LENGTH"])
				assert.Equal(t, "bread", gitops.FleetSecrets["FLEET_SECRET_BANANA"])

				// Check agent options
				assert.NotNil(t, gitops.AgentOptions)
				assert.Contains(t, string(*gitops.AgentOptions), "\"distributed_denylist_duration\":0")

				// Check reports
				require.Len(t, gitops.Queries, 3)
				assert.Equal(t, "Scheduled query stats", gitops.Queries[0].Name)
				assert.Equal(t, "orbit_info", gitops.Queries[1].Name)
				assert.Equal(t, "darwin,linux,windows", gitops.Queries[1].Platform)
				assert.Equal(t, "osquery_info", gitops.Queries[2].Name)

				// Check software
				if test.isTeam {
					require.Len(t, gitops.Software.Packages, 2)
					if name == "team_config_with_paths_and_only_sha256" {
						require.Empty(t, gitops.Software.Packages[0].URL)
						require.True(t, gitops.Software.Packages[0].InstallDuringSetup.Value)
						require.True(t, gitops.Software.Packages[1].InstallDuringSetup.Value)
					} else {
						require.Equal(t, "https://statics.teams.cdn.office.net/production-osx/enterprise/webview2/lkg/MicrosoftTeams.pkg", gitops.Software.Packages[0].URL)
					}
					require.Equal(t, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", gitops.Software.Packages[0].SHA256)
					require.False(t, gitops.Software.Packages[0].SelfService)
					require.Equal(t, "https://ftp.mozilla.org/pub/firefox/releases/129.0.2/mac/en-US/Firefox%20129.0.2.pkg", gitops.Software.Packages[1].URL)
					require.True(t, gitops.Software.Packages[1].SelfService)

					require.Len(t, gitops.Software.AppStoreApps, 1)
					require.Equal(t, gitops.Software.AppStoreApps[0].AppStoreID, "123456")
					require.False(t, gitops.Software.AppStoreApps[0].SelfService)
				}

				// Check policies
				expectedPoliciesCount := 5
				if test.isTeam {
					expectedPoliciesCount = 9
				}
				require.Len(t, gitops.Policies, expectedPoliciesCount)
				assert.Equal(t, "😊 Failing policy", gitops.Policies[0].Name)
				assert.Equal(t, "Passing policy", gitops.Policies[1].Name)
				assert.Equal(t, "No root logins (macOS, Linux)", gitops.Policies[2].Name)
				assert.Equal(t, "🔥 Failing policy", gitops.Policies[3].Name)
				assert.Equal(t, "linux", gitops.Policies[3].Platform)
				assert.Equal(t, "😊😊 Failing policy", gitops.Policies[4].Name)
				if test.isTeam {
					assert.Equal(t, "Microsoft Teams on macOS installed and up to date", gitops.Policies[5].Name)
					assert.NotNil(t, gitops.Policies[5].InstallSoftware)

					if name == "team_config_with_paths_and_only_sha256" {
						assert.Equal(t, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", gitops.Policies[5].InstallSoftware.Other.HashSHA256)
					} else {
						assert.Equal(t, "./microsoft-teams.pkg.software.yml", gitops.Policies[5].InstallSoftware.Other.PackagePath)
						assert.Equal(t, "https://statics.teams.cdn.office.net/production-osx/enterprise/webview2/lkg/MicrosoftTeams.pkg", gitops.Policies[5].InstallSoftwareURL)
					}

					assert.Equal(t, "Slack on macOS is installed", gitops.Policies[6].Name)
					assert.NotNil(t, gitops.Policies[6].InstallSoftware)
					assert.Equal(t, "123456", gitops.Policies[6].InstallSoftware.Other.AppStoreID)

					assert.Equal(t, "Script run policy", gitops.Policies[7].Name)
					assert.NotNil(t, gitops.Policies[7].RunScript)
					assert.Equal(t, "./lib/collect-fleetd-logs.sh", gitops.Policies[7].RunScript.Path)

					assert.Equal(t, "🔥 Failing policy with script", gitops.Policies[8].Name)
					assert.NotNil(t, gitops.Policies[8].RunScript)
					// . or .. depending on whether with paths or without
					assert.Contains(t, gitops.Policies[8].RunScript.Path, "./lib/collect-fleetd-logs.sh")
				}
			},
		)
	}
}

func TestGitOpsHostNameTemplate(t *testing.T) {
	t.Parallel()

	t.Run("valid string parses", func(t *testing.T) {
		config := getTeamConfig([]string{"controls"})
		config += "controls:\n  name_template: \"iPad $FLEET_VAR_HOST_HARDWARE_SERIAL\"\n"
		gitops, err := gitOpsFromString(t, config)
		require.NoError(t, err)
		nameTemplate, ok := gitops.Controls.NameTemplate.(string)
		require.True(t, ok, "name_template should be a string")
		require.Equal(t, "iPad $FLEET_VAR_HOST_HARDWARE_SERIAL", nameTemplate)
	})

	t.Run("integer value rejected", func(t *testing.T) {
		config := getTeamConfig([]string{"controls"})
		config += "controls:\n  name_template: 42\n"
		_, err := gitOpsFromString(t, config)
		require.ErrorContains(t, err, "name_template")
		require.ErrorContains(t, err, "must be a string")
	})

	t.Run("map value rejected", func(t *testing.T) {
		config := getTeamConfig([]string{"controls"})
		config += "controls:\n  name_template:\n    foo: bar\n"
		_, err := gitOpsFromString(t, config)
		require.ErrorContains(t, err, "name_template")
		require.ErrorContains(t, err, "must be a string")
	})

	t.Run("null value treated as absent", func(t *testing.T) {
		config := getTeamConfig([]string{"controls"})
		config += "controls:\n  name_template:\n"
		gitops, err := gitOpsFromString(t, config)
		require.NoError(t, err)
		require.Nil(t, gitops.Controls.NameTemplate)
	})

	t.Run("Set returns true when only name_template present", func(t *testing.T) {
		c := GitOpsControls{NameTemplate: "iPad $FLEET_VAR_HOST_HARDWARE_SERIAL"}
		require.True(t, c.Set())
	})
}

func TestGitOpsControlsBooleanKeys(t *testing.T) {
	t.Parallel()

	for _, key := range []string{"enable_disk_encryption", "macos_recovery_lock_password_enabled", "windows_require_bitlocker_pin"} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()

			for name, value := range map[string]string{"string": `"yes-please"`, "number": "1", "map": "\n    foo: bar"} {
				t.Run(name+" rejected", func(t *testing.T) {
					config := getTeamConfig([]string{"controls"})
					config += "controls:\n  " + key + ": " + value + "\n"
					_, err := gitOpsFromString(t, config)
					require.ErrorContains(t, err, "'controls."+key+"' must be a boolean")
				})
			}

			for name, value := range map[string]string{"bool": "true", "null": ""} {
				t.Run(name+" accepted", func(t *testing.T) {
					config := getTeamConfig([]string{"controls"})
					config += "controls:\n  " + key + ": " + value + "\n"
					_, err := gitOpsFromString(t, config)
					require.NoError(t, err)
				})
			}
		})
	}
}

func TestDuplicatePolicyNames(t *testing.T) {
	t.Parallel()
	config := getGlobalConfig([]string{"policies"})
	config += `
policies:
  - name: My policy
    platform: linux
    query: SELECT 1 FROM osquery_info WHERE start_time < 0;
  - name: My policy
    platform: windows
    query: SELECT 1;
`
	_, err := gitOpsFromString(t, config)
	assert.ErrorContains(t, err, "duplicate policy names")
}

func TestManualLabelEmptyHostList(t *testing.T) {
	t.Parallel()
	config := getGlobalConfig([]string{})
	config += `
labels:
  - name: TestLabel
    description: Label for testing
    hosts: []
    label_membership_type: manual`

	gitops, err := gitOpsFromString(t, config)
	require.NoError(t, err)
	require.NotNil(t, gitops.Labels[0].Hosts)
	assert.Empty(t, gitops.Labels[0].Hosts)
}

func TestManualLabelNullHostsKey(t *testing.T) {
	t.Parallel()
	config := getGlobalConfig([]string{})
	config += `
labels:
  - name: TestLabel
    description: Label for testing
    hosts:
    label_membership_type: manual`

	gitops, err := gitOpsFromString(t, config)
	require.NoError(t, err)
	// hosts key present with null value should produce a non-nil empty slice
	// (meaning "clear all hosts"), distinct from a nil slice (key omitted,
	// meaning "preserve existing membership").
	require.NotNil(t, gitops.Labels[0].Hosts)
	assert.Empty(t, gitops.Labels[0].Hosts)
}

func TestLabelInvalidFieldCombinations(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		label       string
		wantErrs    []string
		notWantErrs []string
	}{
		{
			name: "manual label with query",
			label: `
labels:
  - name: bad
    label_membership_type: manual
    query: SELECT 1`,
			wantErrs: []string{`label "bad" is declared as manual but contains a query`},
		},
		{
			name: "manual label with criteria",
			label: `
labels:
  - name: bad
    label_membership_type: manual
    criteria:
      vital: end_user_idp_group
      operator: "="
      value: Engineering`,
			wantErrs: []string{`label "bad" is declared as manual but contains criteria`},
		},
		{
			name: "manual label with platform",
			label: `
labels:
  - name: bad
    label_membership_type: manual
    platform: darwin`,
			wantErrs: []string{`label "bad" is declared as manual but contains a platform`},
		},
		{
			name: "manual label with all invalid fields",
			label: `
labels:
  - name: bad
    label_membership_type: manual
    query: SELECT 1
    platform: darwin
    criteria:
      vital: end_user_idp_group
      operator: "="
      value: Engineering`,
			wantErrs: []string{
				`label "bad" is declared as manual but contains a query`,
				`label "bad" is declared as manual but contains criteria`,
				`label "bad" is declared as manual but contains a platform`,
			},
		},
		{
			name: "dynamic label with criteria",
			label: `
labels:
  - name: bad
    label_membership_type: dynamic
    query: SELECT 1
    criteria:
      vital: end_user_idp_group
      operator: "="
      value: Engineering`,
			wantErrs: []string{`label "bad" is declared as dynamic but contains criteria`},
		},
		{
			name: "dynamic label with hosts",
			label: `
labels:
  - name: bad
    label_membership_type: dynamic
    query: SELECT 1
    hosts:
      - host1`,
			wantErrs: []string{`label "bad" is declared as dynamic but contains hosts`},
		},
		{
			name: "dynamic label missing query",
			label: `
labels:
  - name: bad
    label_membership_type: dynamic`,
			wantErrs: []string{`label "bad" is declared as dynamic but is missing a query`},
		},
		{
			name: "dynamic label with invalid platform",
			label: `
labels:
  - name: bad
    label_membership_type: dynamic
    query: SELECT 1
    platform: invalidplatform`,
			wantErrs: []string{`label "bad" has invalid platform: "invalidplatform"`},
		},
		{
			name: "dynamic label with valid platform is ok",
			label: `
labels:
  - name: ok
    label_membership_type: dynamic
    query: SELECT 1
    platform: darwin`,
		},
		{
			name: "host_vitals label with query",
			label: `
labels:
  - name: bad
    label_membership_type: host_vitals
    query: SELECT 1
    criteria:
      vital: end_user_idp_group
      operator: "="
      value: Engineering`,
			wantErrs: []string{`label "bad" is declared as host_vitals but contains a query`},
		},
		{
			name: "host_vitals label with platform",
			label: `
labels:
  - name: bad
    label_membership_type: host_vitals
    platform: darwin
    criteria:
      vital: end_user_idp_group
      operator: "="
      value: Engineering`,
			wantErrs: []string{`label "bad" is declared as host_vitals but contains a platform`},
		},
		{
			name: "host_vitals label with hosts",
			label: `
labels:
  - name: bad
    label_membership_type: host_vitals
    criteria:
      vital: end_user_idp_group
      operator: "="
      value: Engineering
    hosts:
      - host1`,
			wantErrs: []string{`label "bad" is declared as host_vitals but contains hosts`},
		},
		{
			name: "host_vitals label missing criteria",
			label: `
labels:
  - name: bad
    label_membership_type: host_vitals`,
			wantErrs: []string{`label "bad" is declared as host_vitals but is missing criteria`},
		},
		{
			name: "valid manual label",
			label: `
labels:
  - name: ok
    label_membership_type: manual
    hosts:
      - host1`,
		},
		{
			name: "valid dynamic label",
			label: `
labels:
  - name: ok
    label_membership_type: dynamic
    query: SELECT 1`,
		},
		{
			name: "valid host_vitals label",
			label: `
labels:
  - name: ok
    label_membership_type: host_vitals
    criteria:
      vital: end_user_idp_group
      operator: "="
      value: Engineering`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			config := getGlobalConfig([]string{})
			config += tt.label
			_, err := gitOpsFromString(t, config)
			if len(tt.wantErrs) == 0 {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				for _, wantErr := range tt.wantErrs {
					require.ErrorContains(t, err, wantErr)
				}
			}
			for _, notWantErr := range tt.notWantErrs {
				if err != nil {
					assert.NotContains(t, err.Error(), notWantErr)
				}
			}
		})
	}
}

func TestDuplicateQueryNames(t *testing.T) {
	t.Parallel()
	config := getGlobalConfig([]string{"reports"})
	config += `
reports:
- name: orbit_info
  query: SELECT * from orbit_info;
  interval: 0
  platform: darwin,linux,windows
  min_osquery_version: all
  observer_can_run: false
  automations_enabled: true
  logging: snapshot
- name: "Orbit_Info "
  query: SELECT 1;
  interval: 300
  platform: windows
  min_osquery_version: all
  observer_can_run: false
  automations_enabled: true
  logging: snapshot
`
	_, err := gitOpsFromString(t, config)
	assert.ErrorContains(t, err, "duplicate report names: [orbit_info]")
}

func TestDuplicateLabelNames(t *testing.T) {
	t.Parallel()
	config := getGlobalConfig([]string{})
	config += `
labels:
  - name: TestLabel
    hosts: []
    label_membership_type: manual
  - name: "testlabel "
    hosts: []
    label_membership_type: manual`
	_, err := gitOpsFromString(t, config)
	assert.ErrorContains(t, err, "duplicate label names: [TestLabel]")
}

func TestUnicodeQueryNames(t *testing.T) {
	t.Parallel()
	config := getGlobalConfig([]string{"reports"})
	config += `
reports:
- name: 😊 orbit_info
  query: SELECT * from orbit_info;
  interval: 0
  platform: darwin,linux,windows
  min_osquery_version: all
  observer_can_run: false
  automations_enabled: true
  logging: snapshot
`
	_, err := gitOpsFromString(t, config)
	assert.ErrorContains(t, err, "`name` must be in ASCII")
}

func TestUnicodeTeamName(t *testing.T) {
	t.Parallel()
	config := getTeamConfig([]string{"name"})
	config += `name: 😊 TeamName`
	_, err := gitOpsFromString(t, config)
	assert.NoError(t, err)
}

func TestWhitespaceOnlyTeamName(t *testing.T) {
	t.Parallel()
	config := getTeamConfig([]string{"name"})
	config += `name: "     "`
	_, err := gitOpsFromString(t, config)
	require.Error(t, err)
	require.Contains(t, err.Error(), "fleet 'name' is required")
}

func TestTeamNameWithoutLetterOrNumber(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"🚀", "🚀🚀🚀", "🚀 🚀", "!!!", "---", "「」", "・・・"} {
		config := getTeamConfig([]string{"name"})
		config += fmt.Sprintf("name: %q", name)
		_, err := gitOpsFromString(t, config)
		require.ErrorContains(t, err, "fleet 'name' must include at least one letter or number", name)
	}
	for _, name := range []string{"開発", "Ingeniería", "2026", "Fleet 🚀"} {
		config := getTeamConfig([]string{"name"})
		config += fmt.Sprintf("name: %q", name)
		gitops, err := gitOpsFromString(t, config)
		require.NoError(t, err, name)
		require.Equal(t, name, *gitops.TeamName)
	}
}

func TestMissingNameErrorMessages(t *testing.T) {
	t.Parallel()

	// Empty default.yml should report the generic missing-name guidance.
	defaultPath, defaultBase := createNamedFileOnTempDir(t, "default.yml", "")
	_, err := parseGitOpsFile(defaultPath, defaultBase, nil, nopLogf)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "No `name` was provided")
	assert.Contains(t, err.Error(), "add `org_settings:` as a top-level key.")
	assert.Contains(t, err.Error(), "Otherwise, use `name` to specify the fleet name.")

	// Empty no-team.yml should report the removed file name.
	noTeamPath, noTeamBase := createNamedFileOnTempDir(t, "no-team.yml", "")
	_, err = parseGitOpsFile(noTeamPath, noTeamBase, nil, nopLogf)
	require.Error(t, err)
	assert.Contains(t, err.Error(), removedNoTeamFileMessage(t))

	// Empty unassigned.yml should report the Unassigned name requirement.
	unassignedPath, unassignedBase := createNamedFileOnTempDir(t, "unassigned.yml", "")
	_, err = parseGitOpsFile(unassignedPath, unassignedBase, nil, nopLogf)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "`name` must be `Unassigned` for `unassigned.yml`")

	// Any other team file missing `name` should report the generic requirement.
	teamPath, teamBase := createNamedFileOnTempDir(t, "workstations.yml", "")
	_, err = parseGitOpsFile(teamPath, teamBase, nil, nopLogf)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "No `name` was provided")
	assert.Contains(t, err.Error(), "add `org_settings:` as a top-level key.")
	assert.Contains(t, err.Error(), "Otherwise, use `name` to specify the fleet name.")
}

func TestPaddedTeamNameIsTrimmed(t *testing.T) {
	t.Parallel()
	config := getTeamConfig([]string{"name"})
	config += `name: "  Team Name  "`
	gitOps, err := gitOpsFromString(t, config)
	require.NoError(t, err)
	require.NotNil(t, gitOps.TeamName)
	require.Equal(t, "Team Name", *gitOps.TeamName)
}

func TestVarExpansion(t *testing.T) {
	os.Setenv("MACOS_OS", "darwin")
	os.Setenv("LINUX_OS", "linux")
	os.Setenv("EMPTY_VAR", "")
	t.Cleanup(func() {
		os.Unsetenv("MACOS_OS")
		os.Unsetenv("LINUX_OS")
		os.Unsetenv("EMPTY_VAR")
	})
	config := getGlobalConfig([]string{"reports"})
	config += `
reports:
- name: orbit_info \$NOT_EXPANDED \\\$ALSO_NOT_EXPANDED
  query: "SELECT * from orbit_info; -- double quotes are escaped by YAML after Fleet's escaping of backslashes \\\\\$NOT_EXPANDED"
  interval: 0
  platform: $MACOS_OS,${LINUX_OS},windows$EMPTY_VAR
  min_osquery_version: all
  observer_can_run: false
  automations_enabled: true
  logging: snapshot
  description: 'single quotes are not escaped by YAML \\\$NOT_EXPANDED'
`
	gitOps, err := gitOpsFromString(t, config)
	require.NoError(t, err)
	require.Len(t, gitOps.Queries, 1)
	require.Equal(t, "darwin,linux,windows", gitOps.Queries[0].Platform)
	require.Equal(t, `orbit_info $NOT_EXPANDED \$ALSO_NOT_EXPANDED`, gitOps.Queries[0].Name)
	require.Equal(t, `single quotes are not escaped by YAML \$NOT_EXPANDED`, gitOps.Queries[0].Description)
	require.Equal(t, `SELECT * from orbit_info; -- double quotes are escaped by YAML after Fleet's escaping of backslashes \$NOT_EXPANDED`, gitOps.Queries[0].Query)

	config = getGlobalConfig([]string{"reports"})
	config += `
reports:
- name: orbit_info $NOT_DEFINED
  query: SELECT * from orbit_info;
  interval: 0
  platform: darwin,linux,windows
  min_osquery_version: all
  observer_can_run: false
  automations_enabled: true
  logging: snapshot
`
	_, err = gitOpsFromString(t, config)
	require.Error(t, err)
	require.Contains(t, err.Error(), `environment variable "NOT_DEFINED" not set; if you intended the literal string $NOT_DEFINED then please escape it as \$NOT_DEFINED.`)
}

func TestMixingGlobalAndTeamConfig(t *testing.T) {
	t.Parallel()

	// Mixing org_settings and team name
	config := getGlobalConfig(nil)
	config += "name: TeamName\n"
	_, err := gitOpsFromString(t, config)
	assert.ErrorContains(t, err, "'org_settings' cannot be used with 'name', 'settings'")

	// Mixing org_settings and settings (formerly settings)
	config = getGlobalConfig(nil)
	config += "settings:\n  secrets: []\n"
	_, err = gitOpsFromString(t, config)
	assert.ErrorContains(t, err, "'org_settings' cannot be used with 'name', 'settings'")

	// Mixing org_settings and team name and settings
	config = getGlobalConfig(nil)
	config += "name: TeamName\n"
	config += "settings:\n  secrets: []\n"
	_, err = gitOpsFromString(t, config)
	assert.ErrorContains(t, err, "'org_settings' cannot be used with 'name', 'settings'")
}

func TestInvalidGitOpsYaml(t *testing.T) {
	t.Parallel()

	// Bad YAML
	_, err := gitOpsFromString(t, "bad:\nbad")
	assert.ErrorContains(t, err, "failed to unmarshal")

	for _, name := range []string{"global", "team"} {
		t.Run(
			name, func(t *testing.T) {
				isTeam := name == "team"
				getConfig := getGlobalConfig
				if isTeam {
					getConfig = getTeamConfig
				}

				if isTeam {
					// Invalid top level key
					config := getConfig(nil)
					config += "unknown_key:\n"
					_, err = gitOpsFromString(t, config)
					assert.ErrorContains(t, err, "unknown top-level field")

					// Invalid team name
					config = getConfig([]string{"name"})
					config += "name: [2]\n"
					_, err = gitOpsFromString(t, config)
					assert.ErrorContains(t, err, "expected type string but got array")

					// Missing team name
					config = getConfig([]string{"name"})
					config += "name:\n"
					_, err = gitOpsFromString(t, config)
					assert.ErrorContains(t, err, "'name' is required")

					// Invalid settings
					config = getConfig([]string{"settings"})
					config += "settings:\n  path: [2]\n"
					_, err = gitOpsFromString(t, config)
					assert.ErrorContains(t, err, "expected type string but got array")

					// Invalid settings in a separate file
					tmpFile, err := os.CreateTemp(t.TempDir(), "*settings.yml")
					require.NoError(t, err)
					_, err = tmpFile.WriteString("[2]")
					require.NoError(t, err)
					config = getConfig([]string{"settings"})
					config += fmt.Sprintf("%s:\n  path: %s\n", "settings", tmpFile.Name())
					_, err = gitOpsFromStringInDir(t, filepath.Dir(tmpFile.Name()), config)
					assert.ErrorContains(t, err, "expected type fleet.BaseItem but got array")

					// Invalid secrets 1
					config = getConfig([]string{"settings"})
					config += "settings:\n  secrets: bad\n"
					_, err = gitOpsFromString(t, config)
					assert.ErrorContains(t, err, "must be a list of secret items")

					// Invalid secrets 2
					config = getConfig([]string{"settings"})
					config += "settings:\n  secrets: [2]\n"
					_, err = gitOpsFromString(t, config)
					assert.ErrorContains(t, err, "must have a 'secret' key")

					// Missing settings is now allowed (defaults to null, clearing team settings).
					config = getConfig([]string{"settings"})
					_, err = gitOpsFromString(t, config)
					assert.NoError(t, err)

					// settings is now allowed on "unassigned.yml" for webhook settings
					config = getConfig([]string{"name", "settings"}) // Exclude settings with secrets
					config += "name: Unassigned\n"
					noTeamPath1, noTeamBasePath1 := createNamedFileOnTempDir(t, "unassigned.yml", config)
					gitops, err := parseGitOpsFile(noTeamPath1, noTeamBasePath1, nil, nopLogf)
					assert.NoError(t, err)
					assert.NotNil(t, gitops)

					// No team with valid webhook_settings should work
					config = getConfig([]string{"name", "settings"})
					config += "name: Unassigned\nsettings:\n  webhook_settings:\n    failing_policies_webhook:\n      enable_failing_policies_webhook: true\n"
					noTeamPath2, noTeamBasePath2 := createNamedFileOnTempDir(t, "unassigned.yml", config)
					gitops, err = parseGitOpsFile(noTeamPath2, noTeamBasePath2, nil, nopLogf)
					assert.NoError(t, err)
					assert.NotNil(t, gitops)

					// No team with invalid settings option should fail
					config = getConfig([]string{"name", "settings"})
					config += "name: Unassigned\nsettings:\n  features:\n    enable_host_users: false\n"
					noTeamPath3, noTeamBasePath3 := createNamedFileOnTempDir(t, "unassigned.yml", config)
					_, err = parseGitOpsFile(noTeamPath3, noTeamBasePath3, nil, nopLogf)
					require.ErrorContains(t, err, "unsupported settings option 'features' in unassigned.yml - only 'webhook_settings' is allowed")

					// No team with multiple settings options (one valid, one invalid) should fail
					config = getConfig([]string{"name", "settings"})
					config += "name: Unassigned\nsettings:\n  webhook_settings:\n    failing_policies_webhook:\n      enable_failing_policies_webhook: true\n  secrets:\n    - secret: test\n"
					noTeamPath4, noTeamBasePath4 := createNamedFileOnTempDir(t, "unassigned.yml", config)
					_, err = parseGitOpsFile(noTeamPath4, noTeamBasePath4, nil, nopLogf)
					require.ErrorContains(t, err, "unsupported settings option 'secrets' in unassigned.yml - only 'webhook_settings' is allowed")

					// No team with host_status_webhook in webhook_settings should fail
					config = getConfig([]string{"name", "settings"})
					config += "name: Unassigned\nsettings:\n  webhook_settings:\n    host_status_webhook:\n      enable_host_status_webhook: true\n    failing_policies_webhook:\n      enable_failing_policies_webhook: true\n"
					noTeamPath5a, noTeamBasePath5a := createNamedFileOnTempDir(t, "unassigned.yml", config)
					_, err = parseGitOpsFile(noTeamPath5a, noTeamBasePath5a, nil, nopLogf)
					require.ErrorContains(t, err, "unsupported webhook_settings option 'host_status_webhook' in unassigned.yml - only 'failing_policies_webhook' and 'host_activities_webhook' are allowed")

					// No team with vulnerabilities_webhook in webhook_settings should fail
					config = getConfig([]string{"name", "settings"})
					config += "name: Unassigned\nsettings:\n  webhook_settings:\n    vulnerabilities_webhook:\n      enable_vulnerabilities_webhook: true\n"
					noTeamPath5b, noTeamBasePath5b := createNamedFileOnTempDir(t, "unassigned.yml", config)
					_, err = parseGitOpsFile(noTeamPath5b, noTeamBasePath5b, nil, nopLogf)
					require.ErrorContains(t, err, "unsupported webhook_settings option 'vulnerabilities_webhook' in unassigned.yml - only 'failing_policies_webhook' and 'host_activities_webhook' are allowed")

					// No team with valid host_activities_webhook should work
					config = getConfig([]string{"name", "settings"})
					config += "name: Unassigned\nsettings:\n  webhook_settings:\n    host_activities_webhook:\n      enable_host_activities_webhook: true\n      destination_url: https://example.com/webhook\n"
					noTeamPath5c, noTeamBasePath5c := createNamedFileOnTempDir(t, "unassigned.yml", config)
					gitops, err = parseGitOpsFile(noTeamPath5c, noTeamBasePath5c, nil, nopLogf)
					require.NoError(t, err)
					assert.NotNil(t, gitops)

					// No team with non-object host_activities_webhook should fail
					config = getConfig([]string{"name", "settings"})
					config += "name: Unassigned\nsettings:\n  webhook_settings:\n    host_activities_webhook: bad\n"
					noTeamPath5d, noTeamBasePath5d := createNamedFileOnTempDir(t, "unassigned.yml", config)
					_, err = parseGitOpsFile(noTeamPath5d, noTeamBasePath5d, nil, nopLogf)
					require.ErrorContains(t, err, "'settings.webhook_settings.host_activities_webhook' must be an object or null")

					// No team with a string-valued enable flag should fail instead of silently disabling
					config = getConfig([]string{"name", "settings"})
					config += "name: Unassigned\nsettings:\n  webhook_settings:\n    host_activities_webhook:\n      enable_host_activities_webhook: \"true\"\n      destination_url: https://example.com/webhook\n"
					noTeamPath5e, noTeamBasePath5e := createNamedFileOnTempDir(t, "unassigned.yml", config)
					_, err = parseGitOpsFile(noTeamPath5e, noTeamBasePath5e, nil, nopLogf)
					require.ErrorContains(t, err, "'settings.webhook_settings.host_activities_webhook.enable_host_activities_webhook' must be a boolean")

					// No team with a misspelled key should fail instead of silently disabling
					config = getConfig([]string{"name", "settings"})
					config += "name: Unassigned\nsettings:\n  webhook_settings:\n    host_activities_webhook:\n      enable_host_activity_webhook: true\n      destination_url: https://example.com/webhook\n"
					noTeamPath5f, noTeamBasePath5f := createNamedFileOnTempDir(t, "unassigned.yml", config)
					_, err = parseGitOpsFile(noTeamPath5f, noTeamBasePath5f, nil, nopLogf)
					require.ErrorContains(t, err, "unsupported option 'enable_host_activity_webhook' in settings.webhook_settings.host_activities_webhook")

					// No team with a non-string destination_url should fail
					config = getConfig([]string{"name", "settings"})
					config += "name: Unassigned\nsettings:\n  webhook_settings:\n    host_activities_webhook:\n      enable_host_activities_webhook: true\n      destination_url: 123\n"
					noTeamPath5g, noTeamBasePath5g := createNamedFileOnTempDir(t, "unassigned.yml", config)
					_, err = parseGitOpsFile(noTeamPath5g, noTeamBasePath5g, nil, nopLogf)
					require.ErrorContains(t, err, "'settings.webhook_settings.host_activities_webhook.destination_url' must be a string")

					// The removed name "No team" fails in any file.
					config = getConfig([]string{"name", "settings"})
					config += "name: No team\n"
					noTeamPath6, noTeamBasePath6 := createNamedFileOnTempDir(t, "foobar.yml", config)
					_, err = parseGitOpsFile(noTeamPath6, noTeamBasePath6, nil, nopLogf)
					require.ErrorContains(t, err, removedNoTeamNameMessage(t))

					// The removed file name fails whatever the fleet name is.
					config = getConfig([]string{"name", "settings"})
					config += "name: SomeOtherTeam\nsettings:\n  secrets:\n"
					noTeamPath7, noTeamBasePath7 := createNamedFileOnTempDir(t, "no-team.yml", config)
					_, err = parseGitOpsFile(noTeamPath7, noTeamBasePath7, nil, nopLogf)
					require.ErrorContains(t, err, removedNoTeamFileMessage(t))

					// ... and whether the file defines org settings instead of a fleet.
					noTeamPath7Org, noTeamBasePath7Org := createNamedFileOnTempDir(t, "no-team.yml", "org_settings: {}\n")
					_, err = parseGitOpsFile(noTeamPath7Org, noTeamBasePath7Org, nil, nopLogf)
					require.ErrorContains(t, err, removedNoTeamFileMessage(t))

					// unassigned.yml with a non-"Unassigned" name should fail.
					config = getConfig([]string{"name", "settings"})
					config += "name: SomeOtherTeam\nsettings:\n  secrets:\n"
					unassignedPathBadName, unassignedBasePathBadName := createNamedFileOnTempDir(t, "unassigned.yml", config)
					_, err = parseGitOpsFile(unassignedPathBadName, unassignedBasePathBadName, nil, nopLogf)
					require.ErrorContains(t, err, "`name` must be `Unassigned` for `unassigned.yml`")

					// Both removed names in one file are reported together.
					config = getConfig([]string{"name", "settings"})
					config += "name: No team\n"
					noTeamPath8, noTeamBasePath8 := createNamedFileOnTempDir(t, "no-team.yml", config)
					_, err = parseGitOpsFile(noTeamPath8, noTeamBasePath8, nil, nopLogf)
					require.ErrorContains(t, err, removedNoTeamFileMessage(t))
					require.ErrorContains(t, err, removedNoTeamNameMessage(t))

					// 'Unassigned' team in unassigned.yml should work.
					config = getConfig([]string{"name", "settings"})
					config += "name: Unassigned\n"
					unassignedPath1, unassignedBasePath1 := createNamedFileOnTempDir(t, "unassigned.yml", config)
					gitops, err = parseGitOpsFile(unassignedPath1, unassignedBasePath1, nil, nopLogf)
					assert.NoError(t, err)
					assert.NotNil(t, gitops)
					assert.True(t, gitops.IsNoTeam(), "unassigned.yml should be treated as no-team")
					assert.Equal(t, "Unassigned", *gitops.TeamName)

					// 'Unassigned' team with wrong filename should fail.
					config = getConfig([]string{"name", "settings"})
					config += "name: Unassigned\n"
					unassignedPath2, unassignedBasePath2 := createNamedFileOnTempDir(t, "foobar.yml", config)
					_, err = parseGitOpsFile(unassignedPath2, unassignedBasePath2, nil, nopLogf)
					assert.ErrorContains(t, err, fmt.Sprintf("file `%s` for unassigned hosts must be named `unassigned.yml`", unassignedPath2))

					// 'Unassigned' (case-insensitive) in unassigned.yml should work.
					config = getConfig([]string{"name", "settings"})
					config += "name: unassigned\n"
					unassignedPath3, unassignedBasePath3 := createNamedFileOnTempDir(t, "unassigned.yml", config)
					gitops, err = parseGitOpsFile(unassignedPath3, unassignedBasePath3, nil, nopLogf)
					assert.NoError(t, err)
					assert.NotNil(t, gitops)
					assert.True(t, gitops.IsNoTeam())

					// 'Unassigned' with webhook settings in unassigned.yml should work.
					config = getConfig([]string{"name", "settings"})
					config += "name: Unassigned\nsettings:\n  webhook_settings:\n    failing_policies_webhook:\n      enable_failing_policies_webhook: true\n"
					unassignedPath4, unassignedBasePath4 := createNamedFileOnTempDir(t, "unassigned.yml", config)
					gitops, err = parseGitOpsFile(unassignedPath4, unassignedBasePath4, nil, nopLogf)
					assert.NoError(t, err)
					assert.NotNil(t, gitops)

					// 'Unassigned' with invalid settings option should fail with unassigned.yml in message.
					config = getConfig([]string{"name", "settings"})
					config += "name: Unassigned\nsettings:\n  features:\n    enable_host_users: false\n"
					unassignedPath5, unassignedBasePath5 := createNamedFileOnTempDir(t, "unassigned.yml", config)
					_, err = parseGitOpsFile(unassignedPath5, unassignedBasePath5, nil, nopLogf)
					assert.ErrorContains(t, err, "unsupported settings option 'features' in unassigned.yml")

					// Missing secrets -- should be a no-op (existing secrets preserved)
					config = getConfig([]string{"settings"})
					config += "settings:\n"
					result, err := gitOpsFromString(t, config)
					assert.NoError(t, err)
					_, hasSecrets := result.TeamSettings["secrets"]
					assert.False(t, hasSecrets, "secrets should not be set when omitted from config")
				} else {
					// 'software' is not allowed in global config
					config := getConfig(nil)
					config += "software:\n  packages:\n    - url: https://example.com\n"
					path1, basePath1 := createTempFile(t, "", config)
					appConfig := fleet.EnrichedAppConfig{}
					appConfig.License = &fleet.LicenseInfo{
						Tier: fleet.TierPremium,
					}
					_, err = parseGitOpsFile(path1, basePath1, &appConfig, nopLogf)
					assert.ErrorContains(t, err, "'software' cannot be set on global file")

					// Invalid org_settings
					config = getConfig([]string{"org_settings"})
					config += "org_settings:\n  path: [2]\n"
					_, err = gitOpsFromString(t, config)
					assert.ErrorContains(t, err, "expected type string but got array")

					// Invalid org_settings in a separate file
					tmpFile, err := os.CreateTemp(t.TempDir(), "*org_settings.yml")
					require.NoError(t, err)
					_, err = tmpFile.WriteString("[2]")
					require.NoError(t, err)
					config = getConfig([]string{"org_settings"})
					config += fmt.Sprintf("%s:\n  path: %s\n", "org_settings", tmpFile.Name())
					_, err = gitOpsFromStringInDir(t, filepath.Dir(tmpFile.Name()), config)
					assert.ErrorContains(t, err, "expected type fleet.BaseItem but got array")

					// Invalid secrets 1
					config = getConfig([]string{"org_settings"})
					config += "org_settings:\n  secrets: bad\n"
					_, err = gitOpsFromString(t, config)
					assert.ErrorContains(t, err, "must be a list of secret items")

					// Invalid secrets 2
					config = getConfig([]string{"org_settings"})
					config += "org_settings:\n  secrets: [2]\n"
					_, err = gitOpsFromString(t, config)
					assert.ErrorContains(t, err, "must have a 'secret' key")

					// Invalid secrets 3 (using wrong type in one key)
					config = getConfig([]string{"org_settings"})
					config += "org_settings:\n  secrets: \n    - secret: some secret\n    - secret: 123\n"
					_, err = gitOpsFromString(t, config)
					assert.ErrorContains(t, err, "each item in 'secrets' must have a 'secret' key")

					// Missing secrets -- should be a no-op (existing secrets preserved)
					config = getConfig([]string{"org_settings"})
					config += "org_settings:\n"
					result, err := gitOpsFromString(t, config)
					assert.NoError(t, err)
					_, hasSecrets := result.OrgSettings["secrets"]
					assert.False(t, hasSecrets, "secrets should not be set when omitted from config")

					// Empty secrets (valid, will remove all secrets)
					config = getConfig([]string{"org_settings"})
					config += "org_settings:\n  secrets: \n"
					_, err = gitOpsFromString(t, config)
					assert.NoError(t, err)

					// Bad label spec (float instead of string in hosts)
					config = getConfig([]string{"labels"})
					config += "labels:\n  - name: TestLabel\n    description: Label for testing\n    hosts:\n    - 2.5\n    label_membership_type: manual\n"
					_, err = gitOpsFromString(t, config)
					assert.ErrorContains(t, err, "hosts must be strings or integers, got float 2.5")
				}

				// Invalid agent_options
				config := getConfig([]string{"agent_options"})
				config += "agent_options:\n  path: [2]\n"
				_, err = gitOpsFromString(t, config)
				assert.ErrorContains(t, err, "expected type string but got array")

				// Invalid agent_options in a separate file
				tmpFile, err := os.CreateTemp(t.TempDir(), "*agent_options.yml")
				require.NoError(t, err)
				_, err = tmpFile.WriteString("[2]")
				require.NoError(t, err)
				config = getConfig([]string{"agent_options"})
				config += fmt.Sprintf("%s:\n  path: %s\n", "agent_options", tmpFile.Name())
				_, err = gitOpsFromStringInDir(t, filepath.Dir(tmpFile.Name()), config)
				assert.ErrorContains(t, err, "expected type fleet.BaseItem but got array")

				// Invalid controls
				config = getConfig([]string{"controls"})
				config += "controls:\n  path: [2]\n"
				_, err = gitOpsFromString(t, config)
				assert.ErrorContains(t, err, "expected type string but got array")

				// Invalid controls in a separate file
				tmpFile, err = os.CreateTemp(t.TempDir(), "*controls.yml")
				require.NoError(t, err)
				_, err = tmpFile.WriteString("[2]")
				require.NoError(t, err)
				config = getConfig([]string{"controls"})
				config += fmt.Sprintf("%s:\n  path: %s\n", "controls", tmpFile.Name())
				_, err = gitOpsFromStringInDir(t, filepath.Dir(tmpFile.Name()), config)
				assert.ErrorContains(t, err, "expected type spec.GitOpsControls but got array")

				// Invalid policies
				config = getConfig([]string{"policies"})
				config += "policies:\n  path: [2]\n"
				_, err = gitOpsFromString(t, config)
				assert.ErrorContains(t, err, "expected type []spec.Policy but got object")

				// Invalid policies in a separate file
				tmpFile, err = os.CreateTemp(t.TempDir(), "*policies.yml")
				require.NoError(t, err)
				_, err = tmpFile.WriteString("[2]")
				require.NoError(t, err)
				config = getConfig([]string{"policies"})
				config += fmt.Sprintf("%s:\n  - path: %s\n", "policies", tmpFile.Name())
				_, err = gitOpsFromStringInDir(t, filepath.Dir(tmpFile.Name()), config)
				assert.ErrorContains(t, err, "expected type spec.Policy but got number")

				// Policy name missing
				config = getConfig([]string{"policies"})
				config += "policies:\n  - query: SELECT 1;\n"
				_, err = gitOpsFromString(t, config)
				require.ErrorContains(t, err, "policy name cannot be empty")

				// Policy query missing
				config = getConfig([]string{"policies"})
				config += "policies:\n  - name: Test Policy\n"
				_, err = gitOpsFromString(t, config)
				require.ErrorContains(t, err, "policy query cannot be empty")

				// Invalid reports
				config = getConfig([]string{"reports"})
				config += "reports:\n  path: [2]\n"
				_, err = gitOpsFromString(t, config)
				assert.ErrorContains(t, err, "expected type []spec.Query but got object")

				// Invalid reports in a separate file
				tmpFile, err = os.CreateTemp(t.TempDir(), "*reports.yml")
				require.NoError(t, err)
				_, err = tmpFile.WriteString("[2]")
				require.NoError(t, err)
				config = getConfig([]string{"reports"})
				config += fmt.Sprintf("%s:\n  - path: %s\n", "reports", tmpFile.Name())
				_, err = gitOpsFromStringInDir(t, filepath.Dir(tmpFile.Name()), config)
				assert.ErrorContains(t, err, "expected type spec.Query but got number")

				// Report name missing
				config = getConfig([]string{"reports"})
				config += "reports:\n  - query: SELECT 1;\n"
				_, err = gitOpsFromString(t, config)
				assert.ErrorContains(t, err, "`name` is required")

				// Report SQL missing
				config = getConfig([]string{"reports"})
				config += "reports:\n  - name: Test Query\n"
				_, err = gitOpsFromString(t, config)
				assert.ErrorContains(t, err, "`query` is required")
			},
		)
	}
}

func TestTopLevelGitOpsValidation(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		optsToExclude []string
		shouldPass    bool
		isTeam        bool
	}{
		"all_present_global": {
			optsToExclude: []string{},
			shouldPass:    true,
		},
		"all_present_team": {
			optsToExclude: []string{},
			shouldPass:    true,
			isTeam:        true,
		},
		// Top-level keys besides "name" and "org_settings" are now optional.
		// A file must have either "name" (team) or "org_settings" (global).
		"missing_all_global": {
			optsToExclude: []string{"controls", "reports", "policies", "agent_options", "org_settings"},
		},
		"missing_reports": {
			optsToExclude: []string{"reports"},
			shouldPass:    true,
		},
		"missing_policies": {
			optsToExclude: []string{"policies"},
			shouldPass:    true,
		},
		"missing_agent_options": {
			optsToExclude: []string{"agent_options"},
			shouldPass:    true,
		},
		"missing_org_settings": {
			optsToExclude: []string{"org_settings"},
		},
		"missing_name": {
			optsToExclude: []string{"name"},
			isTeam:        true,
		},
		"missing_settings": {
			optsToExclude: []string{"settings"},
			shouldPass:    true,
			isTeam:        true,
		},
	}
	for name, test := range tests {
		t.Run(
			name, func(t *testing.T) {
				var config string
				if test.isTeam {
					config = getTeamConfig(test.optsToExclude)
				} else {
					config = getGlobalConfig(test.optsToExclude)
				}
				_, err := gitOpsFromString(t, config)
				if test.shouldPass {
					assert.NoError(t, err)
				} else {
					assert.ErrorContains(t, err, "add `org_settings:` as a top-level key")
				}
			},
		)
	}
}

func TestGitOpsNullArrays(t *testing.T) {
	t.Parallel()

	config := getGlobalConfig([]string{"reports", "policies"})
	config += "reports: null\npolicies: ~\n"
	gitops, err := gitOpsFromString(t, config)
	assert.NoError(t, err)
	assert.Nil(t, gitops.Queries)
	assert.Nil(t, gitops.Policies)
}

func TestGitOpsOrgLogo(t *testing.T) {
	t.Parallel()

	// New mode-aware path keys are accepted under org_info.
	t.Run("path keys accepted", func(t *testing.T) {
		config := getGlobalConfig([]string{"org_settings"})
		config += `
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_name: Test Org
    org_logo_path_dark_mode: ./dark.png
    org_logo_path_light_mode: ./light.png
  secrets:
`
		gitops, err := gitOpsFromString(t, config)
		require.NoError(t, err)
		orgInfo := gitops.OrgSettings["org_info"].(map[string]any)
		assert.Equal(t, "./dark.png", orgInfo["org_logo_path_dark_mode"])
		assert.Equal(t, "./light.png", orgInfo["org_logo_path_light_mode"])
	})

	// Setting both a path and a URL for the same mode is rejected at parse time.
	t.Run("path and url mutually exclusive", func(t *testing.T) {
		for _, mode := range []string{"dark", "light"} {
			config := getGlobalConfig([]string{"org_settings"})
			config += fmt.Sprintf(`
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_name: Test Org
    org_logo_path_%[1]s_mode: ./logo.png
    org_logo_url_%[1]s_mode: https://example.com/logo.png
  secrets:
`, mode)
			_, err := gitOpsFromString(t, config)
			require.Error(t, err)
			require.ErrorContains(t, err, "cannot specify both")
			require.ErrorContains(t, err, mode)
		}
	})
}

// TestGitOpsOrgSettingsNestedPathResolution covers issue #45661: relative paths
// inside a nested org_settings file (loaded via org_settings.path) must be
// resolved against that file's directory, not the main file's baseDir.
func TestGitOpsOrgSettingsNestedPathResolution(t *testing.T) {
	t.Parallel()

	// Build a layout where the org_settings file sits in a subdirectory and
	// references assets up one level — the exact shape that fails without the fix.
	setupInDir := func(t *testing.T, tmpDir, orgSettingsBody string) *GitOps {
		t.Helper()

		settingsDir := filepath.Join(tmpDir, "settings")
		require.NoError(t, os.MkdirAll(settingsDir, 0o755))
		require.NoError(t, os.WriteFile(
			filepath.Join(settingsDir, "org.yml"),
			[]byte(orgSettingsBody),
			0o644,
		))

		mainBody := getGlobalConfig([]string{"org_settings"})
		mainBody += "\norg_settings:\n  path: ./settings/org.yml\n"
		mainPath := filepath.Join(tmpDir, "default.yml")
		require.NoError(t, os.WriteFile(mainPath, []byte(mainBody), 0o644))

		gitops, err := parseGitOpsFile(mainPath, tmpDir, nil, nopLogf)
		require.NoError(t, err)
		return gitops
	}
	setup := func(t *testing.T, orgSettingsBody string) (*GitOps, string) {
		t.Helper()
		tmpDir := t.TempDir()
		return setupInDir(t, tmpDir, orgSettingsBody), tmpDir
	}

	t.Run("org_logo_path keys resolve relative to nested file", func(t *testing.T) {
		gitops, tmpDir := setup(t, `
server_settings:
  server_url: https://fleet.example.com
org_info:
  contact_url: https://example.com/contact
  org_name: Test Org
  org_logo_path_dark_mode: ../assets/dark.png
  org_logo_path_light_mode: ../assets/light.png
secrets:
`)
		orgInfo := gitops.OrgSettings["org_info"].(map[string]any)
		assert.Equal(t, filepath.Join(tmpDir, "assets/dark.png"), orgInfo["org_logo_path_dark_mode"])
		assert.Equal(t, filepath.Join(tmpDir, "assets/light.png"), orgInfo["org_logo_path_light_mode"])
	})

	t.Run("EULA paths resolve relative to nested file", func(t *testing.T) {
		gitops, tmpDir := setup(t, `
server_settings:
  server_url: https://fleet.example.com
org_info:
  contact_url: https://example.com/contact
  org_name: Test Org
mdm:
  end_user_license_agreement: ../docs/eula.pdf
  windows_eula: ../docs/terms.md
secrets:
`)
		mdm := gitops.OrgSettings["mdm"].(map[string]any)
		assert.Equal(t, filepath.Join(tmpDir, "docs/eula.pdf"), mdm["end_user_license_agreement"])
		assert.Equal(t, filepath.Join(tmpDir, "docs/terms.md"), mdm["windows_eula"])
	})

	t.Run("yara_rules paths resolve relative to nested file", func(t *testing.T) {
		gitops, tmpDir := setup(t, `
server_settings:
  server_url: https://fleet.example.com
org_info:
  contact_url: https://example.com/contact
  org_name: Test Org
yara_rules:
  - path: ../lib/rule1.yar
secrets:
`)
		rules := gitops.OrgSettings["yara_rules"].([]any)
		require.Len(t, rules, 1)
		assert.Equal(t, filepath.Join(tmpDir, "lib/rule1.yar"), rules[0].(map[string]any)["path"])
	})

	t.Run("absolute paths in nested file are untouched", func(t *testing.T) {
		tmpDir := t.TempDir()
		abs := filepath.Join(tmpDir, "logo.png")
		gitops := setupInDir(t, tmpDir, fmt.Sprintf(`
server_settings:
  server_url: https://fleet.example.com
org_info:
  contact_url: https://example.com/contact
  org_name: Test Org
  org_logo_path_dark_mode: %s
secrets:
`, abs))
		orgInfo := gitops.OrgSettings["org_info"].(map[string]any)
		assert.Equal(t, abs, orgInfo["org_logo_path_dark_mode"])
	})

	t.Run("inline org_settings unchanged", func(t *testing.T) {
		// Regression guard: when org_settings is inline (no path:), values are NOT
		// re-anchored at parse time — they continue through the existing
		// client_appconfig.go resolution path.
		config := getGlobalConfig([]string{"org_settings"})
		config += `
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_name: Test Org
    org_logo_path_dark_mode: ./dark.png
  secrets:
`
		gitops, err := gitOpsFromString(t, config)
		require.NoError(t, err)
		orgInfo := gitops.OrgSettings["org_info"].(map[string]any)
		assert.Equal(t, "./dark.png", orgInfo["org_logo_path_dark_mode"])
	})
}

// TestGitOpsControlsResolveFilePathsAbs verifies that control file paths are
// resolved to absolute paths against the no-team file's own dir. This is what
// lets relative paths (e.g. ../lib/...) survive being grafted onto the global
// config and applied under a different baseDir. The bug it guards against:
// using filepath.Join with a relative baseDir leaves the path relative, so the
// apply-side resolveApplyRelativePath re-anchors it a second time (the
// "generated/generated/..." double-anchor from issue #45661).
func TestGitOpsControlsResolveFilePathsAbs(t *testing.T) {
	t.Parallel()

	t.Run("apply-time paths with ../ become absolute, not double-anchored", func(t *testing.T) {
		controls := GitOpsControls{
			MacOSSetup: &fleet.GitOpsMacOSSetup{
				Software: optjson.SetSlice([]*fleet.MacOSSetupSoftware{
					{PackagePath: "../lib/no-team/app.pkg"},
				}),
				MacOSSetupAssistant: optjson.SetString("../lib/no-team/macos_enrollment.json"),
				Script:              optjson.SetString("../lib/no-team/setup.sh"),
			},
		}

		// "fleets" mirrors the issue layout where unassigned.yml lives in fleets/.
		controls.ResolveFilePathsAbs("fleets")

		for _, got := range []string{
			controls.MacOSSetup.MacOSSetupAssistant.Value,
			controls.MacOSSetup.Script.Value,
			controls.MacOSSetup.Software.Value[0].PackagePath,
		} {
			assert.True(t, filepath.IsAbs(got), "expected absolute path, got %q", got)
			// ../ from fleets/ climbs out of fleets/, so the result must not contain it.
			assert.NotContains(t, got, "fleets/lib", "path should not retain the fleets/lib segment: %q", got)
		}
		assert.True(t, strings.HasSuffix(controls.MacOSSetup.MacOSSetupAssistant.Value, "lib/no-team/macos_enrollment.json"))
	})

	t.Run("parse-time paths and bootstrap URL are left untouched", func(t *testing.T) {
		// controls.scripts are already resolved at parse time, and macos_bootstrap_package
		// is a URL — re-anchoring either here would double-anchor / corrupt them.
		scriptPath := "../lib/no-team/script.sh"
		controls := GitOpsControls{
			MacOSSetup: &fleet.GitOpsMacOSSetup{
				BootstrapPackage: optjson.SetString("https://example.com/bootstrap.pkg"),
			},
			Scripts: []fleet.BaseItem{{Path: &scriptPath}},
		}

		controls.ResolveFilePathsAbs("fleets")

		assert.Equal(t, "https://example.com/bootstrap.pkg", controls.MacOSSetup.BootstrapPackage.Value)
		assert.Equal(t, "../lib/no-team/script.sh", *controls.Scripts[0].Path)
	})

	t.Run("same-dir relative path is anchored exactly once", func(t *testing.T) {
		// Reproduces the user's error: default.yml and unassigned.yml both in generated/,
		// path lib/no-team/... — before the fix this double-anchored to
		// generated/generated/lib/no-team/macos_enrollment.json at apply time.
		controls := GitOpsControls{
			MacOSSetup: &fleet.GitOpsMacOSSetup{
				MacOSSetupAssistant: optjson.SetString("lib/no-team/macos_enrollment.json"),
			},
		}
		controls.ResolveFilePathsAbs("generated")

		got := controls.MacOSSetup.MacOSSetupAssistant.Value
		assert.True(t, filepath.IsAbs(got), "expected absolute path, got %q", got)
		assert.True(t, strings.HasSuffix(got, "generated/lib/no-team/macos_enrollment.json"), "got %q", got)
		assert.Equal(t, 1, strings.Count(got, "generated/lib"), "the generated/ segment must appear once, not be double-anchored: %q", got)
	})

	t.Run("absolute and empty paths are untouched", func(t *testing.T) {
		controls := GitOpsControls{
			MacOSSetup: &fleet.GitOpsMacOSSetup{
				MacOSSetupAssistant: optjson.SetString("/etc/fleet/macos_enrollment.json"),
				Script:              optjson.SetString(""),
			},
		}
		controls.ResolveFilePathsAbs("fleets")
		assert.Equal(t, "/etc/fleet/macos_enrollment.json", controls.MacOSSetup.MacOSSetupAssistant.Value)
		assert.Empty(t, controls.MacOSSetup.Script.Value)
	})

	t.Run("nil MacOSSetup is a no-op", func(t *testing.T) {
		controls := GitOpsControls{}
		assert.NotPanics(t, func() { controls.ResolveFilePathsAbs("fleets") })
	})
}

// TestGitOpsModeYaml exercises the parse-time validator for the
// `org_settings.gitops` block: rejects `exceptions`, enforces the
// repository_url requirement and scheme rules, and accepts well-formed
// inputs.
func TestGitOpsModeYaml(t *testing.T) {
	t.Parallel()

	withGitops := func(body string) string {
		config := getGlobalConfig([]string{"org_settings"})
		config += `
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_name: Test Org
  secrets:
  gitops:
` + body
		return config
	}

	t.Run("https URL with mode enabled is accepted", func(t *testing.T) {
		config := withGitops("    gitops_mode_enabled: true\n    repository_url: https://github.com/example/fleet-config\n")
		gitops, err := gitOpsFromString(t, config)
		require.NoError(t, err)
		gitopsBlock, _ := gitops.OrgSettings["gitops"].(map[string]any)
		require.NotNil(t, gitopsBlock)
		assert.Equal(t, true, gitopsBlock["gitops_mode_enabled"])
		assert.Equal(t, "https://github.com/example/fleet-config", gitopsBlock["repository_url"])
	})

	t.Run("http URL with mode enabled is accepted", func(t *testing.T) {
		config := withGitops("    gitops_mode_enabled: true\n    repository_url: http://internal.example.com/fleet-config\n")
		_, err := gitOpsFromString(t, config)
		require.NoError(t, err)
	})

	t.Run("mode enabled without repository_url is rejected", func(t *testing.T) {
		config := withGitops("    gitops_mode_enabled: true\n")
		_, err := gitOpsFromString(t, config)
		require.Error(t, err)
		assert.ErrorContains(t, err, "repository_url is required when gitops_mode_enabled is true")
	})

	t.Run("mode enabled with empty repository_url is rejected", func(t *testing.T) {
		config := withGitops("    gitops_mode_enabled: true\n    repository_url: \"\"\n")
		_, err := gitOpsFromString(t, config)
		require.Error(t, err)
		assert.ErrorContains(t, err, "repository_url is required when gitops_mode_enabled is true")
	})

	t.Run("repository_url missing scheme is rejected", func(t *testing.T) {
		config := withGitops("    gitops_mode_enabled: true\n    repository_url: github.com/example/fleet-config\n")
		_, err := gitOpsFromString(t, config)
		require.Error(t, err)
		assert.ErrorContains(t, err, "must include protocol")
	})

	t.Run("exceptions block is rejected", func(t *testing.T) {
		config := withGitops("    exceptions:\n      labels: true\n")
		_, err := gitOpsFromString(t, config)
		require.Error(t, err)
		assert.ErrorContains(t, err, "org_settings.gitops.exceptions is not supported via GitOps")
	})

	t.Run("absent gitops block is accepted", func(t *testing.T) {
		config := getGlobalConfig(nil)
		_, err := gitOpsFromString(t, config)
		require.NoError(t, err)
	})
}

func TestGitOpsSSOValidation(t *testing.T) {
	t.Parallel()

	withSSO := func(body string) string {
		config := getGlobalConfig([]string{"org_settings"})
		config += `
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_name: Test Org
  secrets:
  sso_settings:
` + body
		return config
	}

	t.Run("sso_settings absent is accepted", func(t *testing.T) {
		config := getGlobalConfig(nil)
		_, err := gitOpsFromString(t, config)
		require.NoError(t, err)
	})

	t.Run("enable_sso true with both metadata fields empty is rejected", func(t *testing.T) {
		config := withSSO("    enable_sso: true\n    idp_name: Okta\n    entity_id: https://example.com\n    metadata: \"\"\n    metadata_url: \"\"\n")
		_, err := gitOpsFromString(t, config)
		require.Error(t, err)
		assert.ErrorContains(t, err, "When org_settings.sso_settings.enable_sso is true, either metadata or metadata_url must be set")
	})

	t.Run("enable_sso true with both metadata fields absent is rejected", func(t *testing.T) {
		config := withSSO("    enable_sso: true\n    idp_name: Okta\n    entity_id: https://example.com\n")
		_, err := gitOpsFromString(t, config)
		require.Error(t, err)
		assert.ErrorContains(t, err, "When org_settings.sso_settings.enable_sso is true, either metadata or metadata_url must be set")
	})

	t.Run("enable_sso true with metadata only is accepted", func(t *testing.T) {
		config := withSSO("    enable_sso: true\n    idp_name: Okta\n    entity_id: https://example.com\n    metadata: \"<xml/>\"\n")
		_, err := gitOpsFromString(t, config)
		require.NoError(t, err)
	})

	t.Run("enable_sso true with metadata_url only is accepted", func(t *testing.T) {
		config := withSSO("    enable_sso: true\n    idp_name: Okta\n    entity_id: https://example.com\n    metadata_url: https://idp.example.com/metadata\n")
		_, err := gitOpsFromString(t, config)
		require.NoError(t, err)
	})

	t.Run("enable_sso false with empty metadata is accepted", func(t *testing.T) {
		config := withSSO("    enable_sso: false\n")
		_, err := gitOpsFromString(t, config)
		require.NoError(t, err)
	})

	t.Run("enable_sso true with empty idp_name is rejected", func(t *testing.T) {
		config := withSSO("    enable_sso: true\n    idp_name: \"\"\n    entity_id: https://example.com\n    metadata_url: https://idp.example.com/metadata\n")
		_, err := gitOpsFromString(t, config)
		require.Error(t, err)
		assert.ErrorContains(t, err, "When org_settings.sso_settings.enable_sso is true, idp_name must be set")
	})

	t.Run("enable_sso true with empty entity_id is rejected", func(t *testing.T) {
		config := withSSO("    enable_sso: true\n    idp_name: Okta\n    entity_id: \"\"\n    metadata_url: https://idp.example.com/metadata\n")
		_, err := gitOpsFromString(t, config)
		require.Error(t, err)
		assert.ErrorContains(t, err, "When org_settings.sso_settings.enable_sso is true, entity_id must be set")
	})

	t.Run("enable_sso true missing idp_name and entity_id reports both", func(t *testing.T) {
		config := withSSO("    enable_sso: true\n    metadata_url: https://idp.example.com/metadata\n")
		_, err := gitOpsFromString(t, config)
		require.Error(t, err)
		require.ErrorContains(t, err, "idp_name must be set")
		require.ErrorContains(t, err, "entity_id must be set")
	})

	// Note: MDM end-user authentication validation lives at the gitops
	// CLI group level (cmd/fleetctl/fleetctl/gitops.go), not here in the
	// per-file parser, because the enable flag and the IdP settings can
	// live in different files (controls in team files, org_settings in
	// the global file only). See TestValidateGitOpsGroupEUA.

	// Regression guard: the YAML that `fleetctl generate-gitops` produces
	// renders the metadata fields as `metadata: # TODO: ...` (a YAML key with
	// a trailing comment, which parses to nil/empty). This is exactly the
	// state that nearly locked out the reporter in issue #43371 — and is
	// what the validation here is designed to catch. If this test ever
	// stops failing, the safety net is gone.
	t.Run("generate-gitops rendered TODO comment form is rejected", func(t *testing.T) {
		config := withSSO("    enable_sso: true\n    idp_name: Okta\n    entity_id: https://example.com\n    metadata: # TODO: Add your SSO metadata here\n    metadata_url: # TODO: Add your SSO metadata URL here\n")
		_, err := gitOpsFromString(t, config)
		require.Error(t, err)
		assert.ErrorContains(t, err, "When org_settings.sso_settings.enable_sso is true, either metadata or metadata_url must be set")
	})
}

func TestGitOpsPaths(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		isArray    bool
		isTeam     bool
		goodConfig string
	}{
		"org_settings": {
			isArray:    false,
			goodConfig: "secrets: []\n",
		},
		"settings": {
			isArray:    false,
			isTeam:     true,
			goodConfig: "secrets: []\n",
		},
		"controls": {
			isArray:    false,
			goodConfig: "windows_mdm_enabled: true\n",
		},
		"reports": {
			isArray:    true,
			goodConfig: "[]",
		},
		"policies": {
			isArray:    true,
			goodConfig: "[]",
		},
		"agent_options": {
			isArray:    false,
			goodConfig: "name: value\n",
		},
	}

	for name, test := range tests {
		test := test
		name := name
		t.Run(
			name, func(t *testing.T) {
				t.Parallel()

				getConfig := getGlobalConfig
				if test.isTeam {
					getConfig = getTeamConfig
				}

				// Test an absolute top level path
				tmpDir := t.TempDir()
				tmpFile, err := os.CreateTemp(tmpDir, "*good.yml")
				require.NoError(t, err)
				_, err = tmpFile.WriteString(test.goodConfig)
				require.NoError(t, err)
				config := getConfig([]string{name})
				if test.isArray {
					config += fmt.Sprintf("%s:\n  - path: %s\n", name, tmpFile.Name())
				} else {
					config += fmt.Sprintf("%s:\n  path: %s\n", name, tmpFile.Name())
				}
				_, err = gitOpsFromStringInDir(t, filepath.Dir(tmpFile.Name()), config)
				assert.NoError(t, err)

				// Test a relative top level path
				config = getConfig([]string{name})
				mainTmpFile, err := os.CreateTemp(tmpDir, "*main.yml")
				require.NoError(t, err)
				dir, file := filepath.Split(tmpFile.Name())
				if test.isArray {
					config += fmt.Sprintf("%s:\n  - path: ./%s\n", name, file)
				} else {
					config += fmt.Sprintf("%s:\n  path: ./%s\n", name, file)
				}
				err = os.WriteFile(mainTmpFile.Name(), []byte(config), 0o644)
				require.NoError(t, err)

				_, err = parseGitOpsFile(mainTmpFile.Name(), dir, nil, nopLogf)
				assert.NoError(t, err)

				// Test a bad path
				config = getConfig([]string{name})
				if test.isArray {
					config += fmt.Sprintf("%s:\n  - path: ./%s\n", name, "doesNotExist.yml")
				} else {
					config += fmt.Sprintf("%s:\n  path: ./%s\n", name, "doesNotExist.yml")
				}
				err = os.WriteFile(mainTmpFile.Name(), []byte(config), 0o644)
				require.NoError(t, err)

				_, err = parseGitOpsFile(mainTmpFile.Name(), dir, nil, nopLogf)
				assert.ErrorContains(t, err, "no such file or directory")

				// Test a bad file -- cannot be unmarshalled
				tmpFileBad, err := os.CreateTemp(t.TempDir(), "*invalid.yml")
				require.NoError(t, err)
				_, err = tmpFileBad.WriteString("bad:\nbad")
				require.NoError(t, err)
				config = getConfig([]string{name})
				if test.isArray {
					config += fmt.Sprintf("%s:\n  - path: %s\n", name, tmpFileBad.Name())
				} else {
					config += fmt.Sprintf("%s:\n  path: %s\n", name, tmpFileBad.Name())
				}
				_, err = gitOpsFromStringInDir(t, filepath.Dir(tmpFileBad.Name()), config)
				assert.ErrorContains(t, err, "failed to unmarshal")

				// Test a nested path -- bad
				tmpFileBad, err = os.CreateTemp(filepath.Dir(mainTmpFile.Name()), "*bad.yml")
				require.NoError(t, err)
				if test.isArray {
					_, err = tmpFileBad.WriteString(fmt.Sprintf("- path: %s\n", tmpFile.Name()))
				} else {
					_, err = tmpFileBad.WriteString(fmt.Sprintf("path: %s\n", tmpFile.Name()))
				}
				require.NoError(t, err)
				config = getConfig([]string{name})
				dir, file = filepath.Split(tmpFileBad.Name())
				if test.isArray {
					config += fmt.Sprintf("%s:\n  - path: ./%s\n", name, file)
				} else {
					config += fmt.Sprintf("%s:\n  path: ./%s\n", name, file)
				}
				err = os.WriteFile(mainTmpFile.Name(), []byte(config), 0o644)
				require.NoError(t, err)
				_, err = parseGitOpsFile(mainTmpFile.Name(), dir, nil, nopLogf)
				assert.ErrorContains(t, err, "nested paths are not supported")
			},
		)
	}
}

func TestGitOpsGlobalPolicyWithInstallSoftware(t *testing.T) {
	t.Parallel()
	config := getGlobalConfig([]string{"policies"})
	config += `
policies:
- name: Some policy
  query: SELECT 1;
  install_software:
    package_path: ./some_path.yml
`
	_, err := gitOpsFromString(t, config)
	assert.ErrorContains(t, err, "install_software can only be set on fleet-level policies")
}

func TestGitOpsGlobalPolicyWithRunScript(t *testing.T) {
	t.Parallel()
	config := getGlobalConfig([]string{"policies"})
	config += `
policies:
- name: Some policy
  query: SELECT 1;
  run_script:
    path: ./some_path.sh
`
	_, err := gitOpsFromString(t, config)
	assert.ErrorContains(t, err, "run_script can only be set on fleet-level policies")
}

func TestGitOpsPolicyAutomationKeys(t *testing.T) {
	t.Parallel()
	parse := func(t *testing.T, global bool, policies string) (string, error) {
		var config string
		if global {
			config = getGlobalConfig([]string{"policies"})
		} else {
			config = getTeamConfig([]string{"policies"})
		}
		path, basePath := createTempFile(t, "", config+"\npolicies:\n"+policies)
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		return filepath.Base(path), err
	}

	for _, c := range []struct {
		name, policy, keys string
	}{
		{"script and calendar", "  run_script:\n    path: ./script.sh\n  calendar_events_enabled: true\n", "run_script, calendar_events_enabled"},
		{"conditional access and webhook", "  conditional_access_enabled: true\n  webhooks_and_tickets_enabled: true\n",
			"conditional_access_enabled, webhooks_and_tickets_enabled"},
		{"software and webhook", "  install_software:\n    package_path: ./pkg.yml\n  webhooks_and_tickets_enabled: true\n",
			"install_software, webhooks_and_tickets_enabled"},
		{"patch software and webhook", "  type: patch\n  fleet_maintained_app_slug: zoom/darwin\n  install_software: true\n  webhooks_and_tickets_enabled: true\n",
			"install_software, webhooks_and_tickets_enabled"},
		{"profile and calendar", "  resend_configuration_profile: Profile\n  calendar_events_enabled: true\n",
			"resend_configuration_profile, calendar_events_enabled"},
		{"three", "  conditional_access_enabled: true\n  calendar_events_enabled: true\n  webhooks_and_tickets_enabled: true\n",
			"calendar_events_enabled, conditional_access_enabled, webhooks_and_tickets_enabled"},
	} {
		t.Run(c.name, func(t *testing.T) {
			file, err := parse(t, false, "- name: Two automations\n  query: SELECT 1;\n"+c.policy)
			require.ErrorContains(t, err, fmt.Sprintf(`Couldn't apply policy "Two automations" in %s: a policy can only have one automation, but it sets %s.`,
				file, c.keys))
		})
	}

	t.Run("keys turned off don't count", func(t *testing.T) {
		_, err := parse(t, false, `- name: Webhook
  query: SELECT 1;
  calendar_events_enabled: false
  conditional_access_enabled: false
  resend_configuration_profile: " "
  webhooks_and_tickets_enabled: true
`)
		require.NoError(t, err)
	})

	t.Run("policies file", func(t *testing.T) {
		config := getTeamConfig([]string{"policies"}) + "\npolicies:\n  - path: ./lib/policies.yml\n"
		path, basePath := createTempFile(t, "", config)
		require.NoError(t, os.MkdirAll(filepath.Join(basePath, "lib"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(basePath, "lib", "policies.yml"), []byte(`- name: Two automations
  query: SELECT 1;
  calendar_events_enabled: true
  webhooks_and_tickets_enabled: true
`), 0o644))
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.ErrorContains(t, err, `Couldn't apply policy "Two automations" in policies.yml: a policy can only have one automation`)
	})

	t.Run("All fleets", func(t *testing.T) {
		for _, key := range []string{"calendar_events_enabled", "conditional_access_enabled"} {
			file, err := parse(t, true, "- name: Global\n  query: SELECT 1;\n  "+key+": true\n")
			require.ErrorContains(t, err, fmt.Sprintf(`Couldn't apply policy "Global" in %s: "All fleets" policies can only have webhooks_and_tickets_enabled, not %s.`,
				file, key))
		}
		_, err := parse(t, true, "- name: Global\n  query: SELECT 1;\n  webhooks_and_tickets_enabled: true\n")
		require.NoError(t, err)
	})
}

func TestGitOpsTeamPolicyWithInvalidInstallSoftware(t *testing.T) {
	t.Parallel()
	config := getTeamConfig([]string{"policies"})
	config += `
policies:
- name: Some policy
  query: SELECT 1;
  install_software:
    package_path: ./some_path.yml
`
	_, err := gitOpsFromString(t, config)
	assert.ErrorContains(t, err, "failed to read install_software.package_path file")

	config = getTeamConfig([]string{"policies"})
	config += `
policies:
- name: Some policy
  query: SELECT 1;
  install_software:
    package_path:
`
	_, err = gitOpsFromString(t, config)
	assert.ErrorContains(t, err, "install_software must include either a package_path, an app_store_id, a hash_sha256 or a fleet_maintained_app_slug")

	config = getTeamConfig([]string{"policies"})
	config += `
policies:
- name: Some policy
  query: SELECT 1;
  install_software:
    package_path: ./some_path.yml
    app_store_id: "123456"
`
	_, err = gitOpsFromString(t, config)
	require.ErrorContains(t, err, "install_software must have only one of package_path, app_store_id, hash_sha256, or fleet_maintained_app_slug")

	// Software has a URL that's too big
	tooBigURL := fmt.Sprintf("https://ftp.mozilla.org/%s", strings.Repeat("a", 4000-23))
	config = getTeamConfig([]string{"software"})
	config += fmt.Sprintf(`
software:
  packages:
    - url: %s
`, tooBigURL)
	appConfig := fleet.EnrichedAppConfig{}
	appConfig.License = &fleet.LicenseInfo{
		Tier: fleet.TierPremium,
	}
	path, basePath := createTempFile(t, "", config)
	_, err = parseGitOpsFile(path, basePath, &appConfig, nopLogf)
	assert.ErrorContains(t, err, fmt.Sprintf("software URL \"%s\" is too long, must be 4000 characters or less", tooBigURL))

	// Software URL isn't a valid URL
	config = getTeamConfig([]string{"software"})
	invalidURL := "1.2.3://"
	config += fmt.Sprintf(`
software:
  packages:
    - url: %s
`, invalidURL)

	path, basePath = createTempFile(t, "", config)
	_, err = parseGitOpsFile(path, basePath, &appConfig, nopLogf)
	assert.ErrorContains(t, err, fmt.Sprintf("%s is not a valid URL", invalidURL))

	// Software URL refers to a .exe but doesn't have (un)install scripts specified
	config = getTeamConfig([]string{"software"})
	exeURL := "https://download-installer.cdn.mozilla.net/pub/firefox/releases/136.0.4/win64/en-US/Firefox%20Setup%20136.0.4.exe?foo=bar"
	config += fmt.Sprintf(`
software:
  packages:
    - url: %s
`, exeURL)

	path, basePath = createTempFile(t, "", config)
	_, err = parseGitOpsFile(path, basePath, &appConfig, nopLogf)
	assert.ErrorContains(t, err, fmt.Sprintf("software URL %s refers to an .exe package, which requires both install_script and uninstall_script", exeURL))

	// Software URL refers to a .tar.gz but doesn't have (un)install scripts specified (URL doesn't exist as Firefox is all .tar.xz)
	config = getTeamConfig([]string{"software"})
	tgzURL := "https://download-installer.cdn.mozilla.net/pub/firefox/releases/137.0.2/linux-x86_64/en-US/firefox-137.0.2.tar.gz?foo=baz"
	config += fmt.Sprintf(`
software:
  packages:
    - url: %s
`, tgzURL)

	path, basePath = createTempFile(t, "", config)
	_, err = parseGitOpsFile(path, basePath, &appConfig, nopLogf)
	assert.ErrorContains(t, err, fmt.Sprintf("software URL %s refers to a .tar.gz archive, which requires both install_script and uninstall_script", tgzURL))

	// Policy references a VPP app not present on the team
	config = getTeamConfig([]string{"policies"})
	config += `
policies:
- name: Some policy
  query: SELECT 1;
  install_software:
    app_store_id: "123456"
`
	_, err = gitOpsFromString(t, config)
	require.ErrorContains(t, err, "not found on fleet")

	// Policy references a software installer not present in the team.
	config = getTeamConfig([]string{"policies"})
	config += `
policies:
  - path: ./team_install_software.policies.yml
software:
  packages:
    - url: https://ftp.mozilla.org/pub/firefox/releases/129.0.2/mac/en-US/Firefox%20129.0.2.pkg
      self_service: true

`
	path, basePath = createTempFile(t, "", config)
	err = file.Copy(
		filepath.Join("testdata", "team_install_software.policies.yml"),
		filepath.Join(basePath, "team_install_software.policies.yml"),
		0o755,
	)
	require.NoError(t, err)
	err = file.Copy(
		filepath.Join("testdata", "microsoft-teams.pkg.software.yml"),
		filepath.Join(basePath, "microsoft-teams.pkg.software.yml"),
		0o755,
	)
	require.NoError(t, err)
	_, err = parseGitOpsFile(path, basePath, &appConfig, nopLogf)
	require.ErrorContains(
		t, err,
		"install_software.package_path URL https://statics.teams.cdn.office.net/production-osx/enterprise/webview2/lkg/MicrosoftTeams.pkg not found on fleet",
	)

	// Policy references a software installer file that has an invalid yaml.
	config = getTeamConfig([]string{"policies"})
	config += `
policies:
  - path: ./team_install_software.policies.yml
software:
  packages:
    - url: https://ftp.mozilla.org/pub/firefox/releases/129.0.2/mac/en-US/Firefox%20129.0.2.pkg
      self_service: true
`
	path, basePath = createTempFile(t, "", config)
	err = file.Copy(
		filepath.Join("testdata", "team_install_software.policies.yml"),
		filepath.Join(basePath, "team_install_software.policies.yml"),
		0o755,
	)
	require.NoError(t, err)
	err = os.WriteFile( // nolint:gosec
		filepath.Join(basePath, "microsoft-teams.pkg.software.yml"),
		[]byte("invalid yaml"),
		0o755,
	)
	require.NoError(t, err)
	appConfig = fleet.EnrichedAppConfig{}
	appConfig.License = &fleet.LicenseInfo{
		Tier: fleet.TierPremium,
	}
	_, err = parseGitOpsFile(path, basePath, &appConfig, nopLogf)
	assert.ErrorContains(t, err, "file \"./microsoft-teams.pkg.software.yml\" does not contain a valid software package definition")

	// Policy references a software installer file that has multiple pieces of software specified
	config = getTeamConfig([]string{"policies"})
	config += `
policies:
  - path: ./multipkg.policies.yml
software:
  packages:
    - path: ./multiple-packages.yml
`
	path, basePath = createTempFile(t, "", config)
	err = file.Copy(
		filepath.Join("testdata", "multipkg.policies.yml"),
		filepath.Join(basePath, "multipkg.policies.yml"),
		0o755,
	)
	require.NoError(t, err)
	err = file.Copy(
		filepath.Join("testdata", "software", "multiple-packages.yml"),
		filepath.Join(basePath, "multiple-packages.yml"),
		0o755,
	)
	require.NoError(t, err)
	appConfig = fleet.EnrichedAppConfig{}
	appConfig.License = &fleet.LicenseInfo{
		Tier: fleet.TierPremium,
	}
	_, err = parseGitOpsFile(path, basePath, &appConfig, nopLogf)
	assert.ErrorContains(t, err, "contains multiple packages; use install_software.hash_sha256 to select one, or split the packages into single-package YAML files")
}

func TestGitOpsWithStrayScriptEntryWithNoPath(t *testing.T) {
	t.Parallel()
	config := getTeamConfig([]string{"controls"})
	config += `
controls:
  scripts:
    -
`
	_, err := gitOpsFromString(t, config)
	assert.ErrorContains(t, err, `check for a stray "-"`)
}

func TestGitOpsTeamPolicyWithInvalidRunScript(t *testing.T) {
	t.Parallel()
	config := getTeamConfig([]string{"policies"})
	config += `
policies:
- name: Some policy
  query: SELECT 1;
  run_script:
    path: ./some_path.sh
`
	_, err := gitOpsFromString(t, config)
	assert.ErrorContains(t, err, "script file does not exist")

	config = getTeamConfig([]string{"policies"})
	config += `
policies:
- name: Some policy
  query: SELECT 1;
  run_script:
    path:
`
	_, err = gitOpsFromString(t, config)
	assert.ErrorContains(t, err, "empty run_script path")

	// Policy references a script not present in the team.
	config = getTeamConfig([]string{"policies"})
	config += `
policies:
  - path: ./policies/script-policy.yml
software:
controls:
  scripts:
    - path: ./policies/policies2.yml

`
	path, basePath := createTempFile(t, "", config)
	err = file.Copy(
		filepath.Join("testdata", "policies", "script-policy.yml"),
		filepath.Join(basePath, "policies", "script-policy.yml"),
		0o755,
	)
	require.NoError(t, err)
	err = file.Copy(
		filepath.Join("testdata", "lib", "collect-fleetd-logs.sh"),
		filepath.Join(basePath, "lib", "collect-fleetd-logs.sh"),
		0o755,
	)
	require.NoError(t, err)
	appConfig := fleet.EnrichedAppConfig{}
	appConfig.License = &fleet.LicenseInfo{
		Tier: fleet.TierPremium,
	}
	_, err = parseGitOpsFile(path, basePath, &appConfig, nopLogf)
	assert.ErrorContains(
		t, err,
		"was not defined in controls for TeamName",
	)
}

func TestGitOpsPolicyRunScriptName(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	script := filepath.Join(dir, "lib", "x.sh")
	writeTestFile(t, script, "echo hi")

	for _, path := range []string{"lib/x.sh", "lib/x.sh/.", script, script + "/."} {
		config := getTeamConfig([]string{"controls", "policies"}) + fmt.Sprintf(`
controls:
  scripts:
    - path: lib/x.sh
policies:
- name: Some policy
  query: SELECT 1;
  run_script:
    path: %s
`, path)
		result, err := gitOpsFromStringInDir(t, dir, config)
		require.NoError(t, err, path)
		require.Len(t, result.Policies, 1, path)
		require.NotNil(t, result.Policies[0].RunScriptName, path)
		assert.Equal(t, "x.sh", *result.Policies[0].RunScriptName, path)
	}
}

func getGlobalConfig(optsToExclude []string) string {
	return getBaseConfig(topLevelOptions, optsToExclude)
}

func getTeamConfig(optsToExclude []string) string {
	return getBaseConfig(teamLevelOptions, optsToExclude)
}

func getBaseConfig(options map[string]string, optsToExclude []string) string {
	var config string
	for key, value := range options {
		if !slices.Contains(optsToExclude, key) {
			config += value + "\n"
		}
	}
	return config
}

func TestMultiPackageFieldPlacement(t *testing.T) {
	t.Parallel()

	const hashA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const hashB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	// writeConfig writes the fleet-level file plus a package YAML file and returns
	// the parsed result (or error).
	setup := func(t *testing.T, fleetLevel string, packageFile string) (*GitOps, error) {
		config := getTeamConfig([]string{"software"})
		config += "software:\n  packages:\n    - path: software/pkgs.yml\n" + fleetLevel
		path, basePath := createTempFile(t, "", config)
		require.NoError(t, os.MkdirAll(filepath.Join(basePath, "software"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(basePath, "software", "pkgs.yml"), []byte(packageFile), 0o644))
		return parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
	}

	t.Run("happy path keeps per-package fields and inherits fleet-level setup_experience", func(t *testing.T) {
		gitops, err := setup(
			t,
			"      setup_experience: true\n",
			fmt.Sprintf(`- hash_sha256: %s
  self_service: true
  labels_include_all: [macOS]
- hash_sha256: %s
  categories: ["Productivity"]
  labels_include_all: [macOS, IT team]
`, hashA, hashB),
		)
		require.NoError(t, err)
		require.Len(t, gitops.Software.Packages, 2)

		first := gitops.Software.Packages[0]
		assert.True(t, first.SelfService)
		assert.Equal(t, []string{"macOS"}, first.LabelsIncludeAll)
		assert.True(t, first.InstallDuringSetup.Valid && first.InstallDuringSetup.Value)

		second := gitops.Software.Packages[1]
		assert.False(t, second.SelfService)
		assert.Equal(t, []string{"Productivity"}, second.Categories.Value)
		assert.Equal(t, []string{"macOS", "IT team"}, second.LabelsIncludeAll)
		assert.True(t, second.InstallDuringSetup.Valid && second.InstallDuringSetup.Value)
	})

	// self_service and categories set once at the fleet level apply to every package
	// that omits them.
	t.Run("fleet-level self_service and categories inherit to all packages", func(t *testing.T) {
		gitops, err := setup(
			t,
			"      self_service: true\n      categories: [\"Productivity\"]\n",
			fmt.Sprintf(`- hash_sha256: %s
- hash_sha256: %s
`, hashA, hashB),
		)
		require.NoError(t, err)
		require.Len(t, gitops.Software.Packages, 2)
		for _, pkg := range gitops.Software.Packages {
			assert.True(t, pkg.SelfService)
			assert.Equal(t, []string{"Productivity"}, pkg.Categories.Value)
		}
	})

	for _, tc := range []struct {
		name        string
		fleetLevel  string
		packageFile string
		wantErr     string
	}{
		{
			name:       "self_service in both fleet-level and package file",
			fleetLevel: "      self_service: true\n",
			packageFile: fmt.Sprintf(`- hash_sha256: %s
  self_service: true
- hash_sha256: %s
`, hashA, hashB),
			wantErr: "self_service and categories can be specified either in the fleet-level file or in the package YAML file",
		},
		{
			name:       "setup_experience in a package file",
			fleetLevel: "",
			packageFile: fmt.Sprintf(`- hash_sha256: %s
  setup_experience: true
- hash_sha256: %s
`, hashA, hashB),
			wantErr: "setup_experience can be specified only in the fleet-level file",
		},
		{
			name:       "labels in the fleet-level file",
			fleetLevel: "      labels_include_all: [macOS]\n",
			packageFile: fmt.Sprintf(`- hash_sha256: %s
- hash_sha256: %s
`, hashA, hashB),
			wantErr: "Labels can be specified only in the package-level file when adding multiple packages",
		},
		{
			name:       "categories in both fleet-level and package file",
			fleetLevel: "      categories: [\"Productivity\"]\n",
			packageFile: fmt.Sprintf(`- hash_sha256: %s
  categories: ["Dev tools"]
- hash_sha256: %s
`, hashA, hashB),
			wantErr: "self_service and categories can be specified either in the fleet-level file or in the package YAML file",
		},
		{
			name:       "self_service in both, single package",
			fleetLevel: "      self_service: true\n",
			packageFile: fmt.Sprintf(`- hash_sha256: %s
  self_service: true
`, hashA),
			wantErr: "self_service and categories can be specified either in the fleet-level file or in the package YAML file",
		},
		{
			name:       "labels in both fleet-level and package file, single package",
			fleetLevel: "      labels_include_all: [macOS]\n",
			packageFile: fmt.Sprintf(`- hash_sha256: %s
  labels_include_all: [Windows]
`, hashA),
			wantErr: "Labels can be specified either in the fleet-level file or in the package YAML file",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := setup(t, tc.fleetLevel, tc.packageFile)
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}

	// The setup_experience and fleet-level label rules only apply to a file with
	// multiple packages. A single package can set setup_experience in the file and
	// inherit labels from the fleet-level entry.
	t.Run("single package may set setup_experience and inherit fleet-level labels", func(t *testing.T) {
		gitops, err := setup(
			t,
			"      labels_include_all: [macOS]\n",
			fmt.Sprintf(`- hash_sha256: %s
  setup_experience: true
`, hashA),
		)
		require.NoError(t, err)
		require.Len(t, gitops.Software.Packages, 1)
		pkg := gitops.Software.Packages[0]
		assert.True(t, pkg.InstallDuringSetup.Valid && pkg.InstallDuringSetup.Value)
		assert.Equal(t, []string{"macOS"}, pkg.LabelsIncludeAll)
	})

	// Write one package as a bare object, parsing should fail with the Fleet 5 error naming the file.
	t.Run("package file with one package not in a list fails with the Fleet 5 error", func(t *testing.T) {
		_, err := setup(t, "", fmt.Sprintf(`hash_sha256: %s
self_service: true
`, hashA))
		expectedErr := `The single package format in "software/pkgs.yml" is not available anymore. What to use instead: https://fleetdm.com/learn-more-about/fleet-5-upgrade`
		require.ErrorContains(t, err, expectedErr)
	})

	// Write a string as the whole package file, parsing should fail with the list type error.
	t.Run("package file with a string at the top level fails with the type error", func(t *testing.T) {
		_, err := setup(t, "", "just-a-string\n")
		expectedErr := `Couldn't edit "software/pkgs.yml" at "software.packages", expected type []*fleet.SoftwarePackageSpec but got string`
		require.ErrorContains(t, err, expectedErr)
	})

	// A hash-only package (no URL) is identified by its hash, not an empty string.
	t.Run("conflict error identifies a hash-only package by its hash", func(t *testing.T) {
		_, err := setup(
			t,
			"      self_service: true\n",
			fmt.Sprintf(`- hash_sha256: %s
  self_service: true
- hash_sha256: %s
`, hashA, hashB),
		)
		require.Error(t, err)
		assert.Contains(t, err.Error(), hashA)
		assert.NotContains(t, err.Error(), `("")`)
	})

	// When a package has neither url nor hash, it is identified by the package file path
	// rather than an empty string (url/hash are required but validated later).
	t.Run("conflict error falls back to the file path when url and hash are absent", func(t *testing.T) {
		_, err := setup(
			t,
			"      self_service: true\n",
			fmt.Sprintf(`- self_service: true
- hash_sha256: %s
`, hashA),
		)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "pkgs.yml")
		assert.NotContains(t, err.Error(), `("")`)
	})

	// The fleet-level labels rule is file-scope, so it reports once regardless of how
	// many packages the file lists.
	t.Run("labels error is reported once for multiple packages", func(t *testing.T) {
		_, err := setup(
			t,
			"      labels_include_all: [macOS]\n",
			fmt.Sprintf(`- hash_sha256: %s
- hash_sha256: %s
- hash_sha256: %s
`, hashA, hashB, hashA[:63]+"c"),
		)
		require.Error(t, err)
		assert.Equal(t, 1, strings.Count(err.Error(), "Labels can be specified only"))
	})
}

func TestSoftwarePackagesPathWithInline(t *testing.T) {
	t.Parallel()
	config := getTeamConfig([]string{"software"})
	config += `
software:
  packages:
    - path: software/single-package.yml
      icon:
        path: ./foo/bar.png
`

	path, basePath := createTempFile(t, "", config)

	err := file.Copy(
		filepath.Join("testdata", "software", "single-package.yml"),
		filepath.Join(basePath, "software", "single-package.yml"),
		os.FileMode(0o755),
	)
	require.NoError(t, err)

	appConfig := fleet.EnrichedAppConfig{}
	appConfig.License = &fleet.LicenseInfo{
		Tier: fleet.TierPremium,
	}
	_, err = parseGitOpsFile(path, basePath, &appConfig, nopLogf)
	assert.ErrorContains(t, err, "the software package defined in software/single-package.yml must not have icons, scripts, queries, URL, or hash specified at the fleet level")
}

func TestScriptOnlyPackagesPathWithInline(t *testing.T) {
	t.Parallel()
	config := getTeamConfig([]string{"software"})
	config += `
software:
  packages:
    - path: software/script-only.sh
      icon:
        path: ./foo/bar.png
`

	path, basePath := createTempFile(t, "", config)

	err := file.Copy(
		filepath.Join("testdata", "software", "script-only.sh"),
		filepath.Join(basePath, "software", "script-only.sh"),
		os.FileMode(0o755),
	)
	require.NoError(t, err)

	appConfig := fleet.EnrichedAppConfig{}
	appConfig.License = &fleet.LicenseInfo{
		Tier: fleet.TierPremium,
	}
	gitops, err := parseGitOpsFile(path, basePath, &appConfig, nopLogf)
	require.NoError(t, err)
	require.Len(t, gitops.Software.Packages, 1)
	assert.Equal(t, filepath.Join(basePath, "foo", "bar.png"), gitops.Software.Packages[0].Icon.Path)
}

// A path-referenced .py is a script-only package: it must be accepted and
// treated like .sh/.ps1, not rejected as an unsupported extension.
func TestScriptOnlyPackagesPathPy(t *testing.T) {
	t.Parallel()
	config := getTeamConfig([]string{"software"})
	config += `
software:
  packages:
    - path: software/script-only.py
      self_service: true
      icon:
        path: ./foo/bar.png
      uninstall_script:
        path: software/uninstall.sh
      post_install_script:
        path: software/post-install.sh
      pre_install_query:
        path: software/preinstall-query.yml
`

	path, basePath := createTempFile(t, "", config)

	copies := []struct{ src, dst string }{
		{filepath.Join("testdata", "software", "script-only.py"), filepath.Join(basePath, "software", "script-only.py")},
		{filepath.Join("testdata", "software", "install-app.sh"), filepath.Join(basePath, "software", "uninstall.sh")},
		{filepath.Join("testdata", "software", "install-app.sh"), filepath.Join(basePath, "software", "post-install.sh")},
	}
	for _, c := range copies {
		require.NoError(t, file.Copy(c.src, c.dst, os.FileMode(0o755)))
	}
	require.NoError(t, file.Copy(
		filepath.Join("testdata", "lib", "preinstall-query.yml"),
		filepath.Join(basePath, "software", "preinstall-query.yml"),
		os.FileMode(0o644),
	))

	appConfig := fleet.EnrichedAppConfig{}
	appConfig.License = &fleet.LicenseInfo{
		Tier: fleet.TierPremium,
	}
	gitops, err := parseGitOpsFile(path, basePath, &appConfig, nopLogf)
	require.NoError(t, err)
	require.Len(t, gitops.Software.Packages, 1)

	pkg := gitops.Software.Packages[0]
	assert.Equal(t, filepath.Join(basePath, "software", "script-only.py"), pkg.InstallScript.Path)
	assert.Equal(t, filepath.Join(basePath, "foo", "bar.png"), pkg.Icon.Path)
	assert.Equal(t, filepath.Join(basePath, "software", "uninstall.sh"), pkg.UninstallScript.Path)
	assert.Equal(t, filepath.Join(basePath, "software", "post-install.sh"), pkg.PostInstallScript.Path)
	assert.Equal(t, filepath.Join(basePath, "software", "preinstall-query.yml"), pkg.PreInstallQuery.Path)
	assert.True(t, pkg.SelfService)
}

func TestScriptOnlyPackagesWithAdvancedOptions(t *testing.T) {
	t.Parallel()
	config := getTeamConfig([]string{"software"})
	config += `
software:
  packages:
    - path: software/script-only.sh
      self_service: true
      uninstall_script:
        path: software/uninstall.sh
      post_install_script:
        path: software/post-install.sh
      pre_install_query:
        path: software/preinstall-query.yml
`

	path, basePath := createTempFile(t, "", config)

	// The .sh file's contents become the install script; the sibling scripts and
	// query are specified inline in the team YAML for script-only packages.
	copies := []struct{ src, dst string }{
		{filepath.Join("testdata", "software", "script-only.sh"), filepath.Join(basePath, "software", "script-only.sh")},
		{filepath.Join("testdata", "software", "install-app.sh"), filepath.Join(basePath, "software", "uninstall.sh")},
		{filepath.Join("testdata", "software", "install-app.sh"), filepath.Join(basePath, "software", "post-install.sh")},
	}
	for _, c := range copies {
		require.NoError(t, file.Copy(c.src, c.dst, os.FileMode(0o755)))
	}
	require.NoError(t, file.Copy(
		filepath.Join("testdata", "lib", "preinstall-query.yml"),
		filepath.Join(basePath, "software", "preinstall-query.yml"),
		os.FileMode(0o644),
	))

	appConfig := fleet.EnrichedAppConfig{}
	appConfig.License = &fleet.LicenseInfo{
		Tier: fleet.TierPremium,
	}
	gitops, err := parseGitOpsFile(path, basePath, &appConfig, nopLogf)
	require.NoError(t, err)
	require.Len(t, gitops.Software.Packages, 1)

	pkg := gitops.Software.Packages[0]
	assert.Equal(t, filepath.Join(basePath, "software", "script-only.sh"), pkg.InstallScript.Path)
	assert.Equal(t, filepath.Join(basePath, "software", "uninstall.sh"), pkg.UninstallScript.Path)
	assert.Equal(t, filepath.Join(basePath, "software", "post-install.sh"), pkg.PostInstallScript.Path)
	assert.Equal(t, filepath.Join(basePath, "software", "preinstall-query.yml"), pkg.PreInstallQuery.Path)
}

func TestScriptOnlyPackageRejectsURLAtTeamLevel(t *testing.T) {
	t.Parallel()
	config := getTeamConfig([]string{"software"})
	config += `
software:
  packages:
    - path: software/script-only.sh
      url: https://example.com/script-only.sh
`

	path, basePath := createTempFile(t, "", config)
	require.NoError(t, file.Copy(
		filepath.Join("testdata", "software", "script-only.sh"),
		filepath.Join(basePath, "software", "script-only.sh"),
		os.FileMode(0o755),
	))

	appConfig := fleet.EnrichedAppConfig{}
	appConfig.License = &fleet.LicenseInfo{Tier: fleet.TierPremium}
	_, err := parseGitOpsFile(path, basePath, &appConfig, nopLogf)
	// The message must not claim scripts/queries are forbidden — they're allowed
	// for script-only packages.
	require.ErrorContains(t, err, "must not have install_script, URL, or hash specified at the fleet level")
}

func TestIllegalFleetSecret(t *testing.T) {
	t.Parallel()
	config := getGlobalConfig([]string{"policies"})
	config += `
policies:
  - name: $FLEET_SECRET_POLICY
    platform: linux
    query: SELECT 1 FROM osquery_info WHERE start_time < 0;
  - name: My policy
    platform: windows
    query: SELECT 1;
`
	_, err := gitOpsFromString(t, config)
	assert.ErrorContains(t, err, "variables with \"FLEET_SECRET_\" prefix are only allowed")
}

func TestInvalidSoftwareInstallerHash(t *testing.T) {
	appConfig := &fleet.EnrichedAppConfig{}
	appConfig.License = &fleet.LicenseInfo{
		Tier: fleet.TierPremium,
	}
	_, err := parseGitOpsFile("testdata/team_config_invalid_sha.yml", "./testdata", appConfig, nopLogf)
	assert.ErrorContains(t, err, "must be a valid lower-case hex-encoded (64-character) SHA-256 hash value")
}

func TestSoftwareDisplayNameValidation(t *testing.T) {
	t.Parallel()
	appConfig := &fleet.EnrichedAppConfig{}
	appConfig.License = &fleet.LicenseInfo{
		Tier: fleet.TierPremium,
	}

	// Create a string with 256 'a' characters (exceeds 255 limit)
	longDisplayName := strings.Repeat("a", 256)

	t.Run("package_display_name_too_long", func(t *testing.T) {
		config := getTeamConfig([]string{"name", "software"})
		// Use hash instead of URL to avoid script validation before display_name validation
		config += `name: Test Team
software:
  packages:
    - hash_sha256: "abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234"
      display_name: "` + longDisplayName + `"
`
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, appConfig, nopLogf)
		assert.ErrorContains(t, err, "display_name is too long (max 255 characters)")
	})

	t.Run("app_store_display_name_too_long", func(t *testing.T) {
		config := getTeamConfig([]string{"name", "software"})
		config += `name: Test Team
software:
  app_store_apps:
    - app_store_id: "12345"
      display_name: "` + longDisplayName + `"
`
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, appConfig, nopLogf)
		assert.ErrorContains(t, err, "display_name is too long (max 255 characters)")
	})

	t.Run("fleet_maintained_app_display_name_too_long", func(t *testing.T) {
		config := getTeamConfig([]string{"name", "software"})
		config += `name: Test Team
software:
  fleet_maintained_apps:
    - slug: 1password/darwin
      display_name: "` + longDisplayName + `"
`
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, appConfig, nopLogf)
		assert.ErrorContains(t, err, "display_name is too long (max 255 characters)")
	})

	t.Run("fleet_maintained_app_duplicate_slug", func(t *testing.T) {
		config := getTeamConfig([]string{"name", "software"})
		config += `name: Test Team
software:
  fleet_maintained_apps:
    - slug: maccy/darwin
      self_service: true
    - slug: maccy/darwin
      self_service: false
`
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, appConfig, nopLogf)
		assert.ErrorContains(t, err, `duplicate fleet_maintained_apps slugs: [maccy/darwin]`)
	})

	t.Run("fleet_maintained_app_duplicate_slug_different_case", func(t *testing.T) {
		config := getTeamConfig([]string{"name", "software"})
		config += `name: Test Team
software:
  fleet_maintained_apps:
    - slug: maccy/darwin
      self_service: true
    - slug: Maccy/Darwin
      self_service: false
    - slug: maccy/windows
`
		path, basePath := createTempFile(t, "", config)
		_, err := GitOpsFromFile(path, basePath, appConfig, nopLogf)
		assert.ErrorContains(t, err, `duplicate fleet_maintained_apps slugs: [maccy/darwin]`)
	})

	t.Run("multibyte_display_name_at_rune_limit", func(t *testing.T) {
		// 255 multibyte characters fit the utf8mb4 varchar(255) column, so they
		// must be accepted even though they take more than 255 bytes
		multibyteDisplayName := strings.Repeat("é", 255)
		config := getTeamConfig([]string{"name", "software"})
		config += `name: Test Team
software:
  packages:
    - hash_sha256: "abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234"
      display_name: "` + multibyteDisplayName + `"
  app_store_apps:
    - app_store_id: "12345"
      display_name: "` + multibyteDisplayName + `"
  fleet_maintained_apps:
    - slug: 1password/darwin
      display_name: "` + multibyteDisplayName + `"
`
		path, basePath := createTempFile(t, "", config)
		result, err := parseGitOpsFile(path, basePath, appConfig, nopLogf)
		require.NoError(t, err)
		require.Len(t, result.Software.Packages, 1)
		assert.Equal(t, multibyteDisplayName, result.Software.Packages[0].DisplayName)
		require.Len(t, result.Software.AppStoreApps, 1)
		assert.Equal(t, multibyteDisplayName, result.Software.AppStoreApps[0].DisplayName)
		require.Len(t, result.Software.FleetMaintainedApps, 1)
		assert.Equal(t, multibyteDisplayName, result.Software.FleetMaintainedApps[0].DisplayName)
	})

	t.Run("valid_display_name", func(t *testing.T) {
		config := getTeamConfig([]string{"name", "software"})
		// Use hash instead of URL to avoid network calls, and no scripts required
		config += `name: Test Team
software:
  packages:
    - hash_sha256: "abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234"
      display_name: "Custom Package Name"
  app_store_apps:
    - app_store_id: "12345"
      display_name: "Custom VPP App Name"
  fleet_maintained_apps:
    - slug: 1password/darwin
      display_name: "Custom FMA Name"
`
		path, basePath := createTempFile(t, "", config)
		result, err := parseGitOpsFile(path, basePath, appConfig, nopLogf)
		require.NoError(t, err)
		require.Len(t, result.Software.Packages, 1)
		assert.Equal(t, "Custom Package Name", result.Software.Packages[0].DisplayName)
		require.Len(t, result.Software.AppStoreApps, 1)
		assert.Equal(t, "Custom VPP App Name", result.Software.AppStoreApps[0].DisplayName)
		require.Len(t, result.Software.FleetMaintainedApps, 1)
		assert.Equal(t, "Custom FMA Name", result.Software.FleetMaintainedApps[0].DisplayName)

		// the FMA display name must survive the conversion to the package spec used
		// to build the batch payload
		packageSpec := result.Software.FleetMaintainedApps[0].ToSoftwarePackageSpec()
		assert.Equal(t, "Custom FMA Name", packageSpec.DisplayName)
	})
}

func TestWebhookPolicyIDsValidation(t *testing.T) {
	t.Parallel()

	appConfig := &fleet.EnrichedAppConfig{}
	appConfig.License = &fleet.LicenseInfo{
		Tier: fleet.TierPremium,
	}
	removed := func(path string) string {
		entry, ok := removednames.Find(removednames.KindYAMLKey, path, "")
		require.True(t, ok, path)
		return entry.Message()
	}
	fleetRemoved := removed("settings.webhook_settings.failing_policies_webhook.policy_ids")
	orgRemoved := removed("org_settings.webhook_settings.failing_policies_webhook.policy_ids")

	// policy_ids was removed in Fleet 5, so every value of it is rejected.
	for _, c := range []struct {
		name      string
		policyIDs string
	}{
		{"number", "567"},
		{"string", `"567"`},
		{"array", "[567, 890]"},
		{"empty_array", "[]"},
		{"yaml_list", "\n        - 567\n        - 890"},
	} {
		t.Run("no_team_policy_ids_as_"+c.name, func(t *testing.T) {
			config := getTeamConfig([]string{"name", "settings"})
			config += `name: Unassigned
settings:
  webhook_settings:
    failing_policies_webhook:
      enable_failing_policies_webhook: true
      destination_url: https://webhook.site/test
      policy_ids: ` + c.policyIDs + `
      host_batch_size: 0
software:
  packages: []
policies: []
`
			noTeamPath, noTeamBasePath := createNamedFileOnTempDir(t, "unassigned.yml", config)
			_, err := parseGitOpsFile(noTeamPath, noTeamBasePath, appConfig, nopLogf)
			assert.ErrorContains(t, err, fleetRemoved)
		})
	}

	for _, policyIDs := range []string{"567", "[567, 890]"} {
		t.Run("regular_team_policy_ids_"+policyIDs, func(t *testing.T) {
			config := getTeamConfig([]string{"settings"})
			config += `settings:
  secrets:
    - secret: test123
  webhook_settings:
    failing_policies_webhook:
      enable_failing_policies_webhook: true
      destination_url: https://webhook.site/test
      policy_ids: ` + policyIDs + `
      host_batch_size: 0
`
			_, err := gitOpsFromString(t, config)
			assert.ErrorContains(t, err, fleetRemoved)
		})
	}

	t.Run("regular_team_settings_file", func(t *testing.T) {
		config := getTeamConfig([]string{"settings"}) + "settings:\n  path: ./settings.yml\n"
		path, basePath := createTempFile(t, "", config)
		require.NoError(t, os.WriteFile(filepath.Join(basePath, "settings.yml"), []byte(`secrets:
  - secret: test123
webhook_settings:
  failing_policies_webhook:
    policy_ids: [567]
`), 0o644))
		_, err := parseGitOpsFile(path, basePath, appConfig, nopLogf)
		assert.ErrorContains(t, err, "./settings.yml: "+fleetRemoved)
	})

	t.Run("org_settings", func(t *testing.T) {
		config := getGlobalConfig([]string{"org_settings"}) + `org_settings:
  webhook_settings:
    failing_policies_webhook:
      policy_ids: []
`
		_, err := gitOpsFromString(t, config)
		assert.ErrorContains(t, err, orgRemoved)
	})

	t.Run("org_settings_file", func(t *testing.T) {
		config := getGlobalConfig([]string{"org_settings"}) + "org_settings:\n  path: ./org-settings.yml\n"
		path, basePath := createTempFile(t, "", config)
		require.NoError(t, os.WriteFile(filepath.Join(basePath, "org-settings.yml"), []byte(`webhook_settings:
  failing_policies_webhook:
    policy_ids: [567]
`), 0o644))
		_, err := parseGitOpsFile(path, basePath, appConfig, nopLogf)
		assert.ErrorContains(t, err, "./org-settings.yml: "+orgRemoved)
	})

	t.Run("regular_team_webhook_without_policy_ids", func(t *testing.T) {
		config := getTeamConfig([]string{"settings"})
		config += `settings:
  secrets:
    - secret: test123
  webhook_settings:
    failing_policies_webhook:
      enable_failing_policies_webhook: true
      destination_url: https://webhook.site/test
      host_batch_size: 0
`
		gitops, err := gitOpsFromString(t, config)
		assert.NoError(t, err)
		assert.NotNil(t, gitops)
		assert.NotNil(t, gitops.TeamSettings["webhook_settings"])
	})
}

func TestContainsGlobMeta(t *testing.T) {
	t.Parallel()
	tests := []struct {
		input string
		want  bool
	}{
		{"./scripts/foo.sh", false},
		{"./scripts/*.sh", true},
		{"./scripts/**/*.sh", true},
		{"./scripts/[abc].sh", true},
		{"./scripts/{a,b}.sh", true},
		{"./scripts/foo?.sh", true},
		{"", false},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, containsGlobMeta(tt.input), "containsGlobMeta(%q)", tt.input)
	}
}

func TestExpandBaseItems(t *testing.T) {
	t.Parallel()

	// requireErrorContains is a helper that asserts at least one error contains substr.
	requireErrorContains := func(t *testing.T, errs []error, substr string) {
		t.Helper()
		require.NotEmpty(t, errs, "expected errors but got none")
		var found bool
		for _, err := range errs {
			if strings.Contains(err.Error(), substr) {
				found = true
				break
			}
		}
		assert.True(t, found, "expected an error containing %q, got: %v", substr, errs)
	}

	t.Run("basic_glob", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "a.yml"), []byte(""), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "b.yml"), []byte(""), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "c.txt"), []byte(""), 0o644))

		items := []fleet.BaseItem{{Paths: ptr.String("*.yml")}} //nolint:modernize
		result, errs := expandBaseItems(items, dir, "test", GlobExpandOptions{Resolver: testPathResolver(t, dir)})
		require.Empty(t, errs)
		require.Len(t, result, 2)
		assert.Equal(t, filepath.Join(dir, "a.yml"), *result[0].Path)
		assert.Equal(t, filepath.Join(dir, "b.yml"), *result[1].Path)
		assert.Nil(t, result[0].Paths)
		assert.Nil(t, result[1].Paths)
	})

	t.Run("recursive_glob", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		subdir := filepath.Join(dir, "sub")
		require.NoError(t, os.MkdirAll(subdir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "top.yml"), []byte(""), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(subdir, "nested.yml"), []byte(""), 0o644))

		items := []fleet.BaseItem{{Paths: ptr.String("**/*.yml")}} //nolint:modernize
		result, errs := expandBaseItems(items, dir, "test", GlobExpandOptions{Resolver: testPathResolver(t, dir)})
		require.Empty(t, errs)
		require.Len(t, result, 2)
		assert.Equal(t, filepath.Join(subdir, "nested.yml"), *result[0].Path)
		assert.Equal(t, filepath.Join(dir, "top.yml"), *result[1].Path)
	})

	t.Run("mixed_path_and_paths", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "single.yml"), []byte(""), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "glob1.yaml"), []byte(""), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "glob2.yaml"), []byte(""), 0o644))

		items := []fleet.BaseItem{
			{Path: ptr.String("single.yml")}, //nolint:modernize
			{Paths: ptr.String("*.yaml")},    //nolint:modernize
		}
		result, errs := expandBaseItems(items, dir, "test", GlobExpandOptions{Resolver: testPathResolver(t, dir)})
		require.Empty(t, errs)
		require.Len(t, result, 3)
		assert.Equal(t, filepath.Join(dir, "single.yml"), *result[0].Path)
		assert.Equal(t, filepath.Join(dir, "glob1.yaml"), *result[1].Path)
		assert.Equal(t, filepath.Join(dir, "glob2.yaml"), *result[2].Path)
	})

	t.Run("paths_without_glob_error", func(t *testing.T) {
		t.Parallel()
		items := []fleet.BaseItem{{Paths: ptr.String("foo.yml")}} //nolint:modernize
		_, errs := expandBaseItems(items, os.TempDir(), "test", GlobExpandOptions{Resolver: testPathResolver(t, os.TempDir())})
		requireErrorContains(t, errs, `does not contain glob characters`)
	})

	t.Run("path_with_glob_error", func(t *testing.T) {
		t.Parallel()
		items := []fleet.BaseItem{{Path: ptr.String("*.yml")}} //nolint:modernize
		_, errs := expandBaseItems(items, os.TempDir(), "test", GlobExpandOptions{Resolver: testPathResolver(t, os.TempDir())})
		requireErrorContains(t, errs, `contains glob characters`)
	})

	// Filenames containing glob metacharacters should be accepted by "path:"
	// when the literal file exists on disk. Common with Windows MDM CSP
	// profile names like "[AllowSpotlightCollection].xml". Regression test for
	// fleetdm/fleet#43598.
	t.Run("path_with_literal_glob_meta_chars_existing_file", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		filenames := []string{
			"AllowRebootless -[Updates].xml",
			"profile{a,b}.xml",
		}
		for _, name := range filenames {
			require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(""), 0o644))
		}

		items := make([]fleet.BaseItem, 0, len(filenames))
		for _, name := range filenames {
			items = append(items, fleet.BaseItem{Path: ptr.String(name)}) //nolint:modernize
		}
		result, errs := expandBaseItems(items, dir, "test", GlobExpandOptions{Resolver: testPathResolver(t, dir)})
		require.Empty(t, errs)
		require.Len(t, result, len(filenames))
		for i, name := range filenames {
			assert.Equal(t, filepath.Join(dir, name), *result[i].Path)
		}
	})

	t.Run("path_with_glob_meta_chars_missing_file_error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		items := []fleet.BaseItem{{Path: ptr.String("does-not-[exist].xml")}} //nolint:modernize
		_, errs := expandBaseItems(items, dir, "test", GlobExpandOptions{Resolver: testPathResolver(t, dir)})
		requireErrorContains(t, errs, `contains glob characters`)
	})

	t.Run("both_path_and_paths_error", func(t *testing.T) {
		t.Parallel()
		items := []fleet.BaseItem{{Path: ptr.String("foo.yml"), Paths: ptr.String("*.yml")}} //nolint:modernize
		_, errs := expandBaseItems(items, os.TempDir(), "test", GlobExpandOptions{Resolver: testPathResolver(t, os.TempDir())})
		requireErrorContains(t, errs, `cannot have both "path" and "paths"`)
	})

	t.Run("inline_items_passed_through", func(t *testing.T) {
		t.Parallel()
		items := []fleet.BaseItem{{}}
		result, errs := expandBaseItems(items, os.TempDir(), "test", GlobExpandOptions{Resolver: testPathResolver(t, os.TempDir())})
		require.Empty(t, errs)
		require.Len(t, result, 1)
		assert.Nil(t, result[0].Path)
		assert.Nil(t, result[0].Paths)
	})

	t.Run("require_file_reference_error", func(t *testing.T) {
		t.Parallel()
		items := []fleet.BaseItem{{}}
		_, errs := expandBaseItems(items, os.TempDir(), "test", GlobExpandOptions{
			Resolver:             testPathResolver(t, os.TempDir()),
			RequireFileReference: true,
		})
		requireErrorContains(t, errs, `no "path" or "paths" field`)
	})

	// An existing but empty directory is a valid starting point (e.g. the
	// `fleetctl new` scaffold globs over .gitkeep-only folders), so it only warns.
	t.Run("no_matches_existing_dir_warning", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "platforms", "macos", "reports"), 0o755))
		for _, pattern := range []string{
			"*.yml",
			"platforms/*/reports/*.yml",
			"platforms/**/reports/*.yml",
			"platforms/**/*.yml",
		} {
			var warnings []string
			logFn := func(format string, args ...any) {
				warnings = append(warnings, fmt.Sprintf(format, args...))
			}
			items := []fleet.BaseItem{{Paths: new(pattern)}}
			result, errs := expandBaseItems(items, dir, "test", GlobExpandOptions{Resolver: testPathResolver(t, dir), LogFn: logFn})
			require.Empty(t, errs, pattern)
			assert.Empty(t, result, pattern)
			require.Len(t, warnings, 1, pattern)
			assert.Contains(t, warnings[0], "matched no test", pattern)
		}
	})

	t.Run("no_matches_missing_dir_error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "platforms", "macos", "reports"), 0o755))
		for _, pattern := range []string{
			"wrong-dir/reports/*.yml",
			"wrong-dir/**/*.yml",
			"../" + filepath.Base(dir) + "-missing/*.yml",
			"platforms/macos/reprots/*.yml",
			"platforms/*/reprots/*.yml",
			"platforms/**/reprots/*.yml",
			"platfroms/*/reports/*.yml",
		} {
			var warnings []string
			logFn := func(format string, args ...any) {
				warnings = append(warnings, fmt.Sprintf(format, args...))
			}
			items := []fleet.BaseItem{{Paths: new(pattern)}}
			result, errs := expandBaseItems(items, dir, "test", GlobExpandOptions{Resolver: testPathResolver(t, filepath.Dir(dir)), LogFn: logFn})
			require.Len(t, errs, 1, pattern)
			assert.Contains(t, errs[0].Error(), fmt.Sprintf(`test "paths" %q matched no files`, pattern))
			assert.Contains(t, errs[0].Error(), "no directory matches", pattern)
			assert.Empty(t, result, pattern)
			assert.Empty(t, warnings, pattern)
		}
	})

	// A brace group can span the last separator, so each alternative's own
	// directory is checked.
	t.Run("no_matches_brace_alternatives", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "platforms", "macos", "reports"), 0o755))
		for pattern, wantErr := range map[string]bool{
			"{platforms/macos/reports/*.yml,policies/*.yml}":    false,
			"{policies/*.yml,platforms/macos/reports/*.yml}":    false,
			"platforms/macos/{policies/*.yml,reports/*.yml}":    false,
			"platforms/{windows,macos}/{reports/*.yml,x/*.yml}": false,
			"platforms/[m{]acos/{policies/*.yml,reports/*.yml}": false,
			"{policies/*.yml,platforms/macos/reprots/*.yml}":    true,
			"platforms/macos/{policies/*.yml,reprots/*.yml}":    true,
			"platforms/{windows,linux}/{reports/*.yml,x/*.yml}": true,
		} {
			var warnings []string
			logFn := func(format string, args ...any) {
				warnings = append(warnings, fmt.Sprintf(format, args...))
			}
			items := []fleet.BaseItem{{Paths: new(pattern)}}
			result, errs := expandBaseItems(items, dir, "test", GlobExpandOptions{Resolver: testPathResolver(t, dir), LogFn: logFn})
			assert.Empty(t, result, pattern)
			if wantErr {
				require.Len(t, errs, 1, pattern)
				assert.Contains(t, errs[0].Error(), "no directory matches", pattern)
				assert.Empty(t, warnings, pattern)
				continue
			}
			require.Empty(t, errs, pattern)
			require.Len(t, warnings, 1, pattern)
			assert.Contains(t, warnings[0], "matched no test", pattern)
		}
	})

	t.Run("no_matches_base_is_file_error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "reports"), []byte(""), 0o644))
		items := []fleet.BaseItem{{Paths: new("reports/*.yml")}}
		_, errs := expandBaseItems(items, dir, "test", GlobExpandOptions{Resolver: testPathResolver(t, dir)})
		require.Len(t, errs, 1)
		assert.Contains(t, errs[0].Error(), "no directory matches")
	})

	t.Run("all_matches_filtered_out_warning", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte(""), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".gitkeep"), []byte(""), 0o644))
		var warnings []string
		logFn := func(format string, args ...any) {
			warnings = append(warnings, fmt.Sprintf(format, args...))
		}
		items := []fleet.BaseItem{{Paths: new("*")}}
		result, errs := expandBaseItems(items, dir, "test", GlobExpandOptions{Resolver: testPathResolver(t, dir), LogFn: logFn})
		require.Empty(t, errs)
		assert.Empty(t, result)
		require.Len(t, warnings, 3)
		assert.Contains(t, warnings[2], "matched no test")
	})

	t.Run("mixed_path_and_missing_dir_paths_error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "single.yml"), []byte(""), 0o644))
		items := []fleet.BaseItem{
			{Path: new("single.yml")},
			{Paths: new("wrong-dir/*.yml")},
			{Paths: new("also-missing/*.yml")},
		}
		result, errs := expandBaseItems(items, dir, "test", GlobExpandOptions{Resolver: testPathResolver(t, dir)})
		require.Len(t, errs, 2)
		assert.Contains(t, errs[0].Error(), `"wrong-dir/*.yml"`)
		assert.Contains(t, errs[1].Error(), `"also-missing/*.yml"`)
		require.Len(t, result, 1)
		assert.Equal(t, filepath.Join(dir, "single.yml"), *result[0].Path)
	})

	t.Run("duplicate_basenames_error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		sub1 := filepath.Join(dir, "sub1")
		sub2 := filepath.Join(dir, "sub2")
		require.NoError(t, os.MkdirAll(sub1, 0o755))
		require.NoError(t, os.MkdirAll(sub2, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(sub1, "dup.yml"), []byte(""), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(sub2, "dup.yml"), []byte(""), 0o644))

		items := []fleet.BaseItem{{Paths: ptr.String("**/*.yml")}} //nolint:modernize
		_, errs := expandBaseItems(items, dir, "test", GlobExpandOptions{
			Resolver:               testPathResolver(t, dir),
			RequireUniqueBasenames: true,
		})
		requireErrorContains(t, errs, "duplicate test basename")
	})

	t.Run("duplicate_basenames_across_items_error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		sub := filepath.Join(dir, "sub")
		require.NoError(t, os.MkdirAll(sub, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "item.yml"), []byte(""), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(sub, "item.yml"), []byte(""), 0o644))

		items := []fleet.BaseItem{
			{Path: ptr.String("item.yml")},   //nolint:modernize
			{Paths: ptr.String("sub/*.yml")}, //nolint:modernize
		}
		_, errs := expandBaseItems(items, dir, "test", GlobExpandOptions{
			Resolver:               testPathResolver(t, dir),
			RequireUniqueBasenames: true,
		})
		requireErrorContains(t, errs, `duplicate test basename "item.yml"`)
		requireErrorContains(t, errs, `sub/*.yml`)
	})

	t.Run("allowed_extensions_filter", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "good.sh"), []byte("#!/bin/bash"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "bad.txt"), []byte("text"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "bad.py"), []byte("python"), 0o644))

		var warnings []string
		logFn := func(format string, args ...any) {
			warnings = append(warnings, fmt.Sprintf(format, args...))
		}

		items := []fleet.BaseItem{{Paths: ptr.String("*")}} //nolint:modernize
		result, errs := expandBaseItems(items, dir, "test", GlobExpandOptions{
			Resolver:          testPathResolver(t, dir),
			AllowedExtensions: map[string]bool{".sh": true},
			LogFn:             logFn,
		})
		require.Empty(t, errs)
		require.Len(t, result, 1)
		assert.Equal(t, filepath.Join(dir, "good.sh"), *result[0].Path)
		assert.Len(t, warnings, 2)
	})

	t.Run("results_sorted", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "z.yml"), []byte(""), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "a.yml"), []byte(""), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "m.yml"), []byte(""), 0o644))

		items := []fleet.BaseItem{{Paths: ptr.String("*.yml")}} //nolint:modernize
		result, errs := expandBaseItems(items, dir, "test", GlobExpandOptions{Resolver: testPathResolver(t, dir)})
		require.Empty(t, errs)
		require.Len(t, result, 3)
		assert.Equal(t, filepath.Join(dir, "a.yml"), *result[0].Path)
		assert.Equal(t, filepath.Join(dir, "m.yml"), *result[1].Path)
		assert.Equal(t, filepath.Join(dir, "z.yml"), *result[2].Path)
	})

	t.Run("multiple_errors_collected", func(t *testing.T) {
		t.Parallel()
		items := []fleet.BaseItem{{Path: ptr.String("*.yml")}, {Paths: ptr.String("noglob.yml")}} //nolint:modernize
		_, errs := expandBaseItems(items, "", "test", GlobExpandOptions{Resolver: testPathResolver(t, ".")})
		require.Len(t, errs, 2)
		assert.Contains(t, errs[0].Error(), `contains glob characters`)
		assert.Contains(t, errs[1].Error(), `does not contain glob characters`)
	})
}

func TestExpandBraceAlternatives(t *testing.T) {
	t.Parallel()
	for pattern, want := range map[string][]string{
		"reports/*.yml":     {"reports/*.yml"},
		"{a/*.yml,b/*.yml}": {"a/*.yml", "b/*.yml"},
		"{a,b}/{c,d}.yml":   {"a/c.yml", "a/d.yml", "b/c.yml", "b/d.yml"},
		"{a,{b,c}/x}.yml":   {"a.yml", "b/x.yml", "c/x.yml"},
		`\{a,b}/*.yml`:      {`\{a,b}/*.yml`},
		"{a,b/*.yml":        {"{a,b/*.yml"},
		"a}/{b,}*.yml":      {"a}/b*.yml", "a}/*.yml"},
		"[a{]/{b,c}.yml":    {"[a{]/b.yml", "[a{]/c.yml"},
		`[\]{]/{b,c}.yml`:   {`[\]{]/b.yml`, `[\]{]/c.yml`},
		"[a/{b,c}.yml":      {"[a/b.yml", "[a/c.yml"},
	} {
		assert.Equal(t, want, expandBraceAlternatives(pattern), pattern)
	}
}

func TestResolveScriptPaths(t *testing.T) {
	t.Parallel()

	t.Run("path_resolves", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "script.sh"), []byte("#!/bin/bash"), 0o644))

		items := []fleet.BaseItem{{Path: ptr.String("script.sh")}} //nolint:modernize
		result, errs := resolveScriptPaths(items, dir, nopLogf, testPathResolver(t, dir))
		require.Empty(t, errs)
		require.Len(t, result, 1)
		assert.Equal(t, filepath.Join(dir, "script.sh"), *result[0].Path)
	})

	t.Run("glob_expands", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "a.sh"), []byte("#!/bin/bash"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "b.sh"), []byte("#!/bin/bash"), 0o644))

		items := []fleet.BaseItem{{Paths: ptr.String("*.sh")}} //nolint:modernize
		result, errs := resolveScriptPaths(items, dir, nopLogf, testPathResolver(t, dir))
		require.Empty(t, errs)
		require.Len(t, result, 2)
	})

	t.Run("glob_filters_non_script_extensions", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "a.sh"), []byte("#!/bin/bash"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "b.ps1"), []byte("Write-Host"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "c.py"), []byte("#!/usr/bin/env python3"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "d.txt"), []byte("not a script"), 0o644))

		items := []fleet.BaseItem{{Paths: ptr.String("*")}} //nolint:modernize
		result, errs := resolveScriptPaths(items, dir, nopLogf, testPathResolver(t, dir))
		require.Empty(t, errs)
		require.Len(t, result, 3)
		got := make([]string, 0, len(result))
		for _, r := range result {
			got = append(got, filepath.Base(*r.Path))
		}
		assert.Equal(t, []string{"a.sh", "b.ps1", "c.py"}, got)
	})

	t.Run("glob_missing_dir_errors", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		items := []fleet.BaseItem{{Paths: new("wrong-dir/*.sh")}}
		_, errs := resolveScriptPaths(items, dir, nopLogf, testPathResolver(t, dir))
		require.Len(t, errs, 1)
		assert.Contains(t, errs[0].Error(), `script "paths" "wrong-dir/*.sh" matched no files`)
	})

	t.Run("inline_not_allowed", func(t *testing.T) {
		t.Parallel()
		items := []fleet.BaseItem{{}}
		_, errs := resolveScriptPaths(items, os.TempDir(), nopLogf, testPathResolver(t, os.TempDir()))
		require.NotEmpty(t, errs)
		assert.Contains(t, errs[0].Error(), `no "path" or "paths" field`)
	})
}

func TestParseLabelsGlob(t *testing.T) {
	t.Parallel()

	t.Run("inline_and_path", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		// Write a label file referenced by path.
		labelFile := filepath.Join(dir, "labels", "from-file.yml")
		require.NoError(t, os.MkdirAll(filepath.Dir(labelFile), 0o755))
		require.NoError(t, os.WriteFile(labelFile, []byte("- name: FileLabel\n  label_membership_type: manual\n"), 0o644))

		top := yamlToRawJSON(t, `
labels:
  - name: InlineLabel
    label_membership_type: manual
  - path: labels/from-file.yml
`)
		result := &GitOps{resolver: testPathResolver(t, dir)}
		multiErr := parseLabels(top, result, dir, nopLogf, "test.yml", nil)
		require.Nil(t, multiErr.ErrorOrNil())
		require.Len(t, result.Labels, 2)
		assert.Equal(t, "InlineLabel", result.Labels[0].Name)
		assert.Equal(t, "FileLabel", result.Labels[1].Name)
	})

	t.Run("glob_expands", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		labelsDir := filepath.Join(dir, "labels")
		require.NoError(t, os.MkdirAll(labelsDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(labelsDir, "a.yml"), []byte("- name: LabelA\n  label_membership_type: manual\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(labelsDir, "b.yml"), []byte("- name: LabelB\n  label_membership_type: manual\n"), 0o644))

		top := yamlToRawJSON(t, `
labels:
  - paths: "labels/*.yml"
`)
		result := &GitOps{resolver: testPathResolver(t, dir)}
		multiErr := parseLabels(top, result, dir, nopLogf, "test.yml", nil)
		require.Nil(t, multiErr.ErrorOrNil())
		require.Len(t, result.Labels, 2)
		assert.Equal(t, "LabelA", result.Labels[0].Name)
		assert.Equal(t, "LabelB", result.Labels[1].Name)
	})
}

func TestLabelsIgnoredInNoTeamFile(t *testing.T) {
	t.Parallel()

	t.Run("unassigned.yml", func(t *testing.T) {
		t.Parallel()

		config := "name: Unassigned\nlabels:\n  - name: test-label\n    query: \"SELECT 1;\"\n    description: test\nsoftware:\npolicies:\n"
		unassignedPath, unassignedBasePath := createNamedFileOnTempDir(t, "unassigned.yml", config)

		var logMessages []string
		captureLogf := func(format string, a ...any) {
			logMessages = append(logMessages, fmt.Sprintf(format, a...))
		}

		gitops, err := parseGitOpsFile(unassignedPath, unassignedBasePath, nil, captureLogf)
		require.NoError(t, err)

		assert.True(t, gitops.LabelsPresent, "labels should be marked as present when explicitly set in unassigned file")
		assert.Empty(t, gitops.Labels, "labels should not be parsed in unassigned file")

		assert.Contains(t, strings.Join(logMessages, "\n"), "'labels' is not supported in unassigned.yml")
	})
}

func TestParsePoliciesPathLabelFilters(t *testing.T) {
	dir := t.TempDir()
	const policy = "- name: FilePolicy\n  query: SELECT 1\n  labels_include_any: [Production]\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "policy.yml"), []byte(policy), 0o644))
	for _, key := range []string{"labels_include_any", "labels_exclude_any"} {
		for _, entry := range []string{"path: policy.yml", "paths: '*.yml'"} {
			t.Run(key+"/"+entry, func(t *testing.T) {
				top := yamlToRawJSON(t, "policies:\n  - "+entry+"\n    "+key+": [Production]\n")
				err := parsePolicies(top, &GitOps{resolver: testPathResolver(t, dir)}, dir, nopLogf, "fleet.yml", nil)
				require.ErrorContains(t, err.ErrorOrNil(), key)
				require.ErrorContains(t, err.ErrorOrNil(), "policy file")
			})
		}
	}
	result := &GitOps{resolver: testPathResolver(t, dir)}
	top := yamlToRawJSON(t, "policies:\n  - path: policy.yml\n")
	err := parsePolicies(top, result, dir, nopLogf, "fleet.yml", nil)
	require.NoError(t, err.ErrorOrNil())
	require.Len(t, result.Policies, 1)
	require.Equal(t, []string{"Production"}, result.Policies[0].LabelsIncludeAny)
}

func TestParsePoliciesGlob(t *testing.T) {
	t.Parallel()

	t.Run("inline_and_path", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		policyFile := filepath.Join(dir, "policies", "from-file.yml")
		require.NoError(t, os.MkdirAll(filepath.Dir(policyFile), 0o755))
		require.NoError(t, os.WriteFile(policyFile, []byte("- name: FilePolicy\n  query: SELECT 1;\n"), 0o644))

		top := yamlToRawJSON(t, `
policies:
  - name: InlinePolicy
    query: SELECT 1;
  - path: policies/from-file.yml
`)
		result := &GitOps{resolver: testPathResolver(t, dir)}
		multiErr := parsePolicies(top, result, dir, nopLogf, "test.yml", nil)
		require.Nil(t, multiErr.ErrorOrNil())
		require.Len(t, result.Policies, 2)
		assert.Equal(t, "InlinePolicy", result.Policies[0].Name)
		assert.Equal(t, "FilePolicy", result.Policies[1].Name)
	})

	t.Run("glob_expands", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		policiesDir := filepath.Join(dir, "policies")
		require.NoError(t, os.MkdirAll(policiesDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(policiesDir, "a.yml"), []byte("- name: PolicyA\n  query: SELECT 1;\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(policiesDir, "b.yml"), []byte("- name: PolicyB\n  query: SELECT 1;\n"), 0o644))

		top := yamlToRawJSON(t, `
policies:
  - paths: "policies/*.yml"
`)
		result := &GitOps{resolver: testPathResolver(t, dir)}
		multiErr := parsePolicies(top, result, dir, nopLogf, "test.yml", nil)
		require.Nil(t, multiErr.ErrorOrNil())
		require.Len(t, result.Policies, 2)
		assert.Equal(t, "PolicyA", result.Policies[0].Name)
		assert.Equal(t, "PolicyB", result.Policies[1].Name)
	})
}

func TestParseReportsGlob(t *testing.T) {
	t.Parallel()

	t.Run("inline_and_path", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		reportFile := filepath.Join(dir, "reports", "from-file.yml")
		require.NoError(t, os.MkdirAll(filepath.Dir(reportFile), 0o755))
		require.NoError(t, os.WriteFile(reportFile, []byte("- name: FileReport\n  query: SELECT 1;\n"), 0o644))

		top := yamlToRawJSON(t, `
reports:
  - name: InlineReport
    query: SELECT 1;
  - path: reports/from-file.yml
`)
		teamName := "TestTeam"
		result := &GitOps{TeamName: &teamName, resolver: testPathResolver(t, dir)}
		multiErr := parseReports(top, result, dir, nopLogf, "test.yml", nil)
		require.Nil(t, multiErr.ErrorOrNil())
		require.Len(t, result.Queries, 2)
		assert.Equal(t, "InlineReport", result.Queries[0].Name)
		assert.Equal(t, "FileReport", result.Queries[1].Name)
	})

	t.Run("glob_expands", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		reportsDir := filepath.Join(dir, "reports")
		require.NoError(t, os.MkdirAll(reportsDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(reportsDir, "a.yml"), []byte("- name: ReportA\n  query: SELECT 1;\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(reportsDir, "b.yml"), []byte("- name: ReportB\n  query: SELECT 1;\n"), 0o644))

		top := yamlToRawJSON(t, `
reports:
  - paths: "reports/*.yml"
`)
		teamName := "TestTeam"
		result := &GitOps{TeamName: &teamName, resolver: testPathResolver(t, dir)}
		multiErr := parseReports(top, result, dir, nopLogf, "test.yml", nil)
		require.Nil(t, multiErr.ErrorOrNil())
		require.Len(t, result.Queries, 2)
		assert.Equal(t, "ReportA", result.Queries[0].Name)
		assert.Equal(t, "ReportB", result.Queries[1].Name)
	})

	// A typo'd directory must fail instead of parsing to zero reports, which
	// would make GitOps delete every existing report.
	t.Run("glob_missing_dir_errors", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "fleets"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "platforms", "macos", "reports"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "platforms", "macos", "reports", "a.yml"), []byte("- name: ReportA\n  query: SELECT 1;\n"), 0o644))

		top := yamlToRawJSON(t, `
reports:
  - paths: "../platforms/*/reprots/*.yml"
`)
		teamName := "TestTeam"
		result := &GitOps{TeamName: &teamName, resolver: testPathResolver(t, dir)}
		multiErr := parseReports(top, result, filepath.Join(dir, "fleets"), nopLogf, "test.yml", nil)
		require.Error(t, multiErr.ErrorOrNil())
		assert.ErrorContains(t, multiErr, `report "paths" "../platforms/*/reprots/*.yml" matched no files`)
	})
}

func TestParseAppStoreAppsGlob(t *testing.T) {
	t.Parallel()

	t.Run("inline_and_path", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		appFile := filepath.Join(dir, "software", "from-file.yml")
		require.NoError(t, os.MkdirAll(filepath.Dir(appFile), 0o755))
		require.NoError(t, os.WriteFile(appFile, []byte("- app_store_id: \"222222\"\n"), 0o644))

		top := yamlToRawJSON(t, `
software:
  app_store_apps:
    - app_store_id: "111111"
    - path: software/from-file.yml
`)
		teamName := "TestTeam"
		result := &GitOps{TeamName: &teamName, resolver: testPathResolver(t, dir)}
		multiErr := parseSoftware(top, result, dir, nopLogf, "test.yml", GitOpsOptions{}, nil)
		require.NoError(t, multiErr.ErrorOrNil())
		require.Len(t, result.Software.AppStoreApps, 2)
		assert.Equal(t, "111111", result.Software.AppStoreApps[0].AppStoreID)
		assert.Equal(t, "222222", result.Software.AppStoreApps[1].AppStoreID)
	})

	t.Run("glob_expands", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		appsDir := filepath.Join(dir, "software")
		require.NoError(t, os.MkdirAll(appsDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(appsDir, "a.yml"), []byte("- app_store_id: \"111111\"\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(appsDir, "b.yml"), []byte("- app_store_id: \"222222\"\n"), 0o644))

		top := yamlToRawJSON(t, `
software:
  app_store_apps:
    - paths: "software/*.yml"
`)
		teamName := "TestTeam"
		result := &GitOps{TeamName: &teamName, resolver: testPathResolver(t, dir)}
		multiErr := parseSoftware(top, result, dir, nopLogf, "test.yml", GitOpsOptions{}, nil)
		require.NoError(t, multiErr.ErrorOrNil())
		require.Len(t, result.Software.AppStoreApps, 2)
		assert.Equal(t, "111111", result.Software.AppStoreApps[0].AppStoreID)
		assert.Equal(t, "222222", result.Software.AppStoreApps[1].AppStoreID)
	})

	t.Run("nested_references_rejected", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		appFile := filepath.Join(dir, "from-file.yml")
		// With an identifier set, only the nested-reference check stops this applying with its glob dropped.
		require.NoError(t, os.WriteFile(appFile, []byte("- path: nested.yml\n- app_store_id: \"333333\"\n  paths: \"*.yml\"\n"), 0o644))

		top := yamlToRawJSON(t, `
software:
  app_store_apps:
    - path: from-file.yml
`)
		teamName := "TestTeam"
		result := &GitOps{TeamName: &teamName, resolver: testPathResolver(t, dir)}
		multiErr := parseSoftware(top, result, dir, nopLogf, "test.yml", GitOpsOptions{}, nil)
		require.Error(t, multiErr.ErrorOrNil())
		assert.Contains(t, multiErr.ErrorOrNil().Error(), "nested paths are not supported: nested.yml")
		assert.Contains(t, multiErr.ErrorOrNil().Error(), "nested paths are not supported: *.yml")
	})
}

func TestParseFleetMaintainedAppsGlob(t *testing.T) {
	t.Parallel()

	t.Run("inline_and_path", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		fmaFile := filepath.Join(dir, "software", "from-file.yml")
		require.NoError(t, os.MkdirAll(filepath.Dir(fmaFile), 0o755))
		require.NoError(t, os.WriteFile(fmaFile, []byte("- slug: file-app/darwin\n"), 0o644))

		top := yamlToRawJSON(t, `
software:
  fleet_maintained_apps:
    - slug: inline-app/darwin
    - path: software/from-file.yml
`)
		teamName := "TestTeam"
		result := &GitOps{TeamName: &teamName, resolver: testPathResolver(t, dir)}
		multiErr := parseSoftware(top, result, dir, nopLogf, "test.yml", GitOpsOptions{}, nil)
		require.NoError(t, multiErr.ErrorOrNil())
		require.Len(t, result.Software.FleetMaintainedApps, 2)
		assert.Equal(t, "inline-app/darwin", result.Software.FleetMaintainedApps[0].Slug)
		assert.Equal(t, "file-app/darwin", result.Software.FleetMaintainedApps[1].Slug)
	})

	t.Run("glob_expands", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		fmasDir := filepath.Join(dir, "software")
		require.NoError(t, os.MkdirAll(fmasDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(fmasDir, "a.yml"), []byte("- slug: app-a/darwin\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(fmasDir, "b.yml"), []byte("- slug: app-b/darwin\n"), 0o644))

		top := yamlToRawJSON(t, `
software:
  fleet_maintained_apps:
    - paths: "software/*.yml"
`)
		teamName := "TestTeam"
		result := &GitOps{TeamName: &teamName, resolver: testPathResolver(t, dir)}
		multiErr := parseSoftware(top, result, dir, nopLogf, "test.yml", GitOpsOptions{}, nil)
		require.NoError(t, multiErr.ErrorOrNil())
		require.Len(t, result.Software.FleetMaintainedApps, 2)
		assert.Equal(t, "app-a/darwin", result.Software.FleetMaintainedApps[0].Slug)
		assert.Equal(t, "app-b/darwin", result.Software.FleetMaintainedApps[1].Slug)
	})

	t.Run("nested_references_rejected", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		fmaFile := filepath.Join(dir, "from-file.yml")
		// With an identifier set, only the nested-reference check stops this applying with its glob dropped.
		require.NoError(t, os.WriteFile(fmaFile, []byte("- path: nested.yml\n- slug: nested/darwin\n  paths: \"*.yml\"\n"), 0o644))

		top := yamlToRawJSON(t, `
software:
  fleet_maintained_apps:
    - path: from-file.yml
`)
		teamName := "TestTeam"
		result := &GitOps{TeamName: &teamName, resolver: testPathResolver(t, dir)}
		multiErr := parseSoftware(top, result, dir, nopLogf, "test.yml", GitOpsOptions{}, nil)
		require.Error(t, multiErr.ErrorOrNil())
		assert.Contains(t, multiErr.ErrorOrNil().Error(), "nested paths are not supported: nested.yml")
		assert.Contains(t, multiErr.ErrorOrNil().Error(), "nested paths are not supported: *.yml")
	})
}

func TestParseSoftwareFieldsBesideFileReference(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		files    map[string]string
		software string
	}{
		{
			name:  "app_store_apps beside path",
			files: map[string]string{"from-file.yml": "- app_store_id: \"222222\"\n"},
			software: `
software:
  app_store_apps:
    - path: from-file.yml
      self_service: true
      labels_include_any: ["Eng"]
`,
		},
		{
			name:  "fleet_maintained_apps beside path",
			files: map[string]string{"from-file.yml": "- slug: file-app/darwin\n"},
			software: `
software:
  fleet_maintained_apps:
    - path: from-file.yml
      self_service: true
      labels_include_any: ["Eng"]
`,
		},
		{
			name:  "fleet_maintained_apps beside paths glob",
			files: map[string]string{"software/a.yml": "- slug: app-a/darwin\n"},
			software: `
software:
  fleet_maintained_apps:
    - paths: "software/*.yml"
      self_service: true
`,
		},
		{
			// A zero value is still a value the referenced file would otherwise override.
			name:  "zero-valued field beside path",
			files: map[string]string{"from-file.yml": "- slug: file-app/darwin\n  self_service: true\n"},
			software: `
software:
  fleet_maintained_apps:
    - path: from-file.yml
      self_service: false
`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for name, content := range tt.files {
				path := filepath.Join(dir, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
			}

			teamName := "TestTeam"
			result := &GitOps{TeamName: &teamName, resolver: testPathResolver(t, dir)}
			multiErr := parseSoftware(yamlToRawJSON(t, tt.software), result, dir, nopLogf, "test.yml", GitOpsOptions{}, nil)
			require.Error(t, multiErr.ErrorOrNil())
			assert.Contains(t, multiErr.ErrorOrNil().Error(), "cannot set other fields")
			assert.Contains(t, multiErr.ErrorOrNil().Error(), "self_service", "the error names the offending keys")
		})
	}
}

// TestGitOpsPolicyReferencesPathSourcedSoftware exercises the full GitOpsFromFile
// pipeline (parseSoftware followed by parsePolicies) to confirm that a policy's
// install_software.fleet_maintained_app_slug/app_store_id correctly cross-references
// fleet_maintained_apps/app_store_apps entries that were themselves sourced from a
// path: reference, not just inline entries.
func TestGitOpsPolicyReferencesPathSourcedSoftware(t *testing.T) {
	t.Parallel()

	t.Run("fleet_maintained_app_slug and app_store_id resolve", func(t *testing.T) {
		t.Parallel()
		config := getTeamConfig([]string{"policies"})
		config += `
software:
  fleet_maintained_apps:
    - path: software/zoom.yml
  app_store_apps:
    - path: software/bear.yml
policies:
  - name: Install Zoom
    query: SELECT 1;
    install_software:
      fleet_maintained_app_slug: zoom/darwin
  - name: Install Bear
    query: SELECT 1;
    install_software:
      app_store_id: "1016366447"
`
		path, basePath := createTempFile(t, "", config)
		require.NoError(t, os.MkdirAll(filepath.Join(basePath, "software"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(basePath, "software", "zoom.yml"), []byte("- slug: zoom/darwin\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(basePath, "software", "bear.yml"), []byte("- app_store_id: \"1016366447\"\n"), 0o644))

		result, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.NoError(t, err)

		require.Len(t, result.Software.FleetMaintainedApps, 1)
		assert.Equal(t, "zoom/darwin", result.Software.FleetMaintainedApps[0].Slug)
		require.Len(t, result.Software.AppStoreApps, 1)
		assert.Equal(t, "1016366447", result.Software.AppStoreApps[0].AppStoreID)

		require.Len(t, result.Policies, 2)
		assert.Equal(t, "zoom/darwin", result.Policies[0].InstallSoftware.Other.FleetMaintainedAppSlug)
		assert.Equal(t, "1016366447", result.Policies[1].InstallSoftware.Other.AppStoreID)
	})

	t.Run("fleet_maintained_app_slug not found when sourced from path", func(t *testing.T) {
		t.Parallel()
		config := getTeamConfig([]string{"policies"})
		config += `
software:
  fleet_maintained_apps:
    - path: software/zoom.yml
policies:
  - name: Install Zoom
    query: SELECT 1;
    install_software:
      fleet_maintained_app_slug: not-zoom/darwin
`
		path, basePath := createTempFile(t, "", config)
		require.NoError(t, os.MkdirAll(filepath.Join(basePath, "software"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(basePath, "software", "zoom.yml"), []byte("- slug: zoom/darwin\n"), 0o644))

		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.ErrorContains(t, err, `fleet_maintained_app_slug "not-zoom/darwin" not found`)
	})
}

func TestGitOpsGlobScripts(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	scriptsDir := filepath.Join(dir, "scripts")
	require.NoError(t, os.MkdirAll(scriptsDir, 0o755))
	scriptsSubDir := filepath.Join(scriptsDir, "sub")
	require.NoError(t, os.MkdirAll(scriptsSubDir, 0o755))

	// Create script files
	require.NoError(t, os.WriteFile(filepath.Join(scriptsDir, "alpha.sh"), []byte("#!/bin/bash\necho alpha"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(scriptsDir, "beta.sh"), []byte("#!/bin/bash\necho beta"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(scriptsDir, "gamma.ps1"), []byte("Write-Host gamma"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(scriptsSubDir, "delta.sh"), []byte("nada"), 0o644))

	// Write a gitops YAML file that uses paths: glob
	config := getGlobalConfig([]string{"controls"})
	config += `controls:
  scripts:
    - paths: scripts/*.sh
    - path: scripts/gamma.ps1
`
	yamlPath := filepath.Join(dir, "gitops.yml")
	require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

	result, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
	require.NoError(t, err)
	require.Len(t, result.Controls.Scripts, 3)

	// Glob results come first (sorted), then the explicit path
	assert.Equal(t, filepath.Join(scriptsDir, "alpha.sh"), *result.Controls.Scripts[0].Path)
	assert.Equal(t, filepath.Join(scriptsDir, "beta.sh"), *result.Controls.Scripts[1].Path)
	assert.Equal(t, filepath.Join(scriptsDir, "gamma.ps1"), *result.Controls.Scripts[2].Path)
}

func TestGitOpsGlobProfiles(t *testing.T) {
	t.Parallel()

	t.Run("macos_profiles", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		profilesDir := filepath.Join(dir, "profiles")
		require.NoError(t, os.MkdirAll(profilesDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "alpha.mobileconfig"), []byte(emptyMCProfile), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "beta.json"), []byte("{}"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "gamma.mobileconfig"), []byte(emptyMCProfile), 0o644))

		config := getGlobalConfig([]string{"controls"})
		config += `controls:
  apple_settings:
    configuration_profiles:
      - paths: profiles/*.mobileconfig
        self_service: true
      - path: profiles/beta.json
        hidden: true
`
		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

		result, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
		require.NoError(t, err)
		macSettings, ok := result.Controls.MacOSSettings.(fleet.GitOpsMacOSSettings)
		require.True(t, ok)
		require.Len(t, macSettings.CustomSettings, 3)

		// Glob results come first (sorted), then the explicit path
		assert.Contains(t, macSettings.CustomSettings[0].Path, "alpha.mobileconfig")
		assert.Contains(t, macSettings.CustomSettings[1].Path, "gamma.mobileconfig")
		assert.Contains(t, macSettings.CustomSettings[2].Path, "beta.json")
		assert.True(t, macSettings.CustomSettings[0].SelfService)
		assert.True(t, macSettings.CustomSettings[1].SelfService)
		assert.False(t, macSettings.CustomSettings[2].SelfService)
		assert.True(t, macSettings.CustomSettings[2].Hidden)
	})

	t.Run("windows_profiles", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		profilesDir := filepath.Join(dir, "profiles")
		require.NoError(t, os.MkdirAll(profilesDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "alpha.xml"), []byte("<xml/>"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "beta.xml"), []byte("<xml/>"), 0o644))

		config := getGlobalConfig([]string{"controls"})
		config += `controls:
  windows_settings:
    configuration_profiles:
      - paths: profiles/*.xml
`
		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

		result, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
		require.NoError(t, err)
		winSettings, ok := result.Controls.WindowsSettings.(fleet.GitOpsWindowsSettings)
		require.True(t, ok)
		require.True(t, winSettings.CustomSettings.Valid)
		require.Len(t, winSettings.CustomSettings.Value, 2)

		assert.Contains(t, winSettings.CustomSettings.Value[0].Path, "alpha.xml")
		assert.Contains(t, winSettings.CustomSettings.Value[1].Path, "beta.xml")
	})

	t.Run("android_profiles", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		profilesDir := filepath.Join(dir, "profiles")
		require.NoError(t, os.MkdirAll(profilesDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "skip.xml"), []byte("<xml/>"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "beta.json"), []byte("{}"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "skip.txt"), []byte("nope"), 0o644))

		config := getGlobalConfig([]string{"controls"})
		config += `controls:
  android_settings:
    configuration_profiles:
      - paths: profiles/*
`
		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

		result, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
		require.NoError(t, err)
		androidSettings, ok := result.Controls.AndroidSettings.(fleet.GitOpsAndroidSettings)
		require.True(t, ok)
		require.True(t, androidSettings.CustomSettings.Valid)
		require.Len(t, androidSettings.CustomSettings.Value, 1)

		// Sorted alphabetically by path
		assert.Contains(t, androidSettings.CustomSettings.Value[0].Path, "beta.json")
	})

	t.Run("name_on_multi_file_glob_is_rejected", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		profilesDir := filepath.Join(dir, "profiles")
		require.NoError(t, os.MkdirAll(profilesDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "a.xml"), []byte("<xml/>"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "b.xml"), []byte("<xml/>"), 0o644))

		config := getGlobalConfig([]string{"controls"})
		config += `controls:
  windows_settings:
    configuration_profiles:
      - paths: profiles/*.xml
        name: Windows Firewall
`
		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

		_, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
		require.Error(t, err)
		require.Contains(t, err.Error(), `controls.windows_settings.configuration_profiles[]: "name" can't be used with a "paths" glob that matches more than one file`)
	})

	t.Run("name_on_single_file_glob_and_description_on_glob", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		profilesDir := filepath.Join(dir, "profiles")
		require.NoError(t, os.MkdirAll(profilesDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "a.mobileconfig"), []byte(emptyMCProfile), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "b.mobileconfig"), []byte(emptyMCProfile), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "only.json"), []byte("{}"), 0o644))

		config := getGlobalConfig([]string{"controls"})
		config += `controls:
  apple_settings:
    configuration_profiles:
      - paths: profiles/*.mobileconfig
        description: Shared by every matched profile
      - paths: profiles/only*.json
        name: The only declaration
        description: One match is fine
`
		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

		result, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
		require.NoError(t, err)
		macSettings, ok := result.Controls.MacOSSettings.(fleet.GitOpsMacOSSettings)
		require.True(t, ok)
		require.Len(t, macSettings.CustomSettings, 3)
		for _, p := range macSettings.CustomSettings[:2] {
			assert.Empty(t, p.Name)
			assert.Equal(t, "Shared by every matched profile", p.Description)
		}
		assert.Contains(t, macSettings.CustomSettings[2].Path, "only.json")
		assert.Equal(t, "The only declaration", macSettings.CustomSettings[2].Name)
		assert.Equal(t, "One match is fine", macSettings.CustomSettings[2].Description)
	})

	t.Run("macos_profiles_with_labels", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		profilesDir := filepath.Join(dir, "profiles")
		require.NoError(t, os.MkdirAll(profilesDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "a.mobileconfig"), []byte(emptyMCProfile), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "b.mobileconfig"), []byte(emptyMCProfile), 0o644))

		config := getGlobalConfig([]string{"controls"})
		config += `controls:
  apple_settings:
    configuration_profiles:
      - paths: profiles/*.mobileconfig
        labels_include_all:
          - MyLabel
`
		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

		result, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
		require.NoError(t, err)
		macSettings, ok := result.Controls.MacOSSettings.(fleet.GitOpsMacOSSettings)
		require.True(t, ok)
		require.Len(t, macSettings.CustomSettings, 2)
		for _, p := range macSettings.CustomSettings {
			assert.Equal(t, []string{"MyLabel"}, p.LabelsIncludeAll)
		}
	})
}

func TestGitOpsOSUpdatesProfileConflict(t *testing.T) {
	t.Parallel()

	const appleDecl = `{"Type":"com.apple.configuration.softwareupdate.enforcement.specific","Identifier":"x","Payload":{}}`
	const windowsProfile = `<Replace><Item><Target><LocURI>./Vendor/MSFT/Policy/Config/Update/x</LocURI></Target></Item></Replace>`

	t.Run("macos updates configured with software update declaration fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "su.json"), []byte(appleDecl), 0o644))

		config := getGlobalConfig([]string{"controls"})
		config += `controls:
  macos_updates:
    minimum_version: "14.0"
    deadline: "2024-01-01"
  apple_settings:
    configuration_profiles:
      - path: su.json
`
		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

		_, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), fleet.OSUpdatesAlreadyConfiguredErrorMessage)
	})

	t.Run("windows updates configured with software update profile fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "su.xml"), []byte(windowsProfile), 0o644))

		config := getGlobalConfig([]string{"controls"})
		config += `controls:
  windows_updates:
    deadline_days: 5
    grace_period_days: 1
  windows_settings:
    configuration_profiles:
      - path: su.xml
`
		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

		_, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), fleet.OSUpdatesAlreadyConfiguredErrorMessage)
	})

	t.Run("software update declaration without configured os updates is allowed", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "su.json"), []byte(appleDecl), 0o644))

		config := getGlobalConfig([]string{"controls"})
		config += `controls:
  apple_settings:
    configuration_profiles:
      - path: su.json
`
		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

		_, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
		require.NoError(t, err)
	})

	t.Run("macos updates configured with non-conflicting profile is allowed", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "plain.mobileconfig"), []byte(emptyMCProfile), 0o644))

		config := getGlobalConfig([]string{"controls"})
		config += `controls:
  macos_updates:
    minimum_version: "14.0"
    deadline: "2024-01-01"
  apple_settings:
    configuration_profiles:
      - path: plain.mobileconfig
`
		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

		_, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
		require.NoError(t, err)
	})
}

func TestGitOpsAppleAccountProvisioning(t *testing.T) {
	t.Parallel()

	const aapControls = `
controls:
  apple_account_provisioning:
    oauth_idp_token_url: https://idp.example.com/oauth2/v1/token
    oauth_idp_client_id: client-id
    oauth_idp_client_secret: super-secret
`

	t.Run("parsed in global config", func(t *testing.T) {
		t.Parallel()
		config := getGlobalConfig([]string{"controls"}) + aapControls
		path, basePath := createTempFile(t, "", config)
		gitops, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.NoError(t, err)
		require.NotNil(t, gitops.Controls.AppleAccountProvisioning)
		aap := gitops.Controls.AppleAccountProvisioning
		assert.Equal(t, "https://idp.example.com/oauth2/v1/token", aap.OAuthIdPTokenURL.Value)
		assert.Equal(t, "client-id", aap.OAuthIdPClientID.Value)
		assert.Equal(t, "super-secret", aap.OAuthIdPClientSecret.Value)
		assert.True(t, gitops.Controls.Set())
	})

	t.Run("nil when omitted", func(t *testing.T) {
		t.Parallel()
		config := getGlobalConfig(nil)
		path, basePath := createTempFile(t, "", config)
		gitops, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.NoError(t, err)
		assert.Nil(t, gitops.Controls.AppleAccountProvisioning)
	})

	t.Run("rejected in a specific team's file", func(t *testing.T) {
		t.Parallel()
		config := getTeamConfig([]string{"controls"}) + aapControls
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "apple_account_provisioning can only be configured in the global configuration")
	})
}

func TestGitOpsEnableProfileValidation(t *testing.T) {
	t.Parallel()

	const controls = "controls:\n  enable_profile_validation: false\n"

	t.Run("parsed in global config", func(t *testing.T) {
		t.Parallel()
		path, basePath := createTempFile(t, "", getGlobalConfig([]string{"controls"})+controls)
		gitops, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.NoError(t, err)
		assert.Equal(t, false, gitops.Controls.EnableProfileValidation)
		assert.True(t, gitops.Controls.Set())
	})

	t.Run("nil when omitted", func(t *testing.T) {
		t.Parallel()
		path, basePath := createTempFile(t, "", getGlobalConfig(nil))
		gitops, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.NoError(t, err)
		assert.Nil(t, gitops.Controls.EnableProfileValidation)
	})

	t.Run("accepted in unassigned.yml", func(t *testing.T) {
		t.Parallel()
		config := getTeamConfig([]string{"name", "settings", "controls"}) + "name: Unassigned\n" + controls
		path, basePath := createNamedFileOnTempDir(t, "unassigned.yml", config)
		gitops, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.NoError(t, err)
		assert.Equal(t, false, gitops.Controls.EnableProfileValidation)
	})

	t.Run("rejected in a specific team's file", func(t *testing.T) {
		t.Parallel()
		path, basePath := createTempFile(t, "", getTeamConfig([]string{"controls"})+controls)
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "enable_profile_validation can only be configured in the global configuration")
	})

	t.Run("rejected in a team's referenced controls file", func(t *testing.T) {
		t.Parallel()
		path, basePath := createTempFile(t, "", getTeamConfig([]string{"controls"})+"controls:\n  path: ./controls.yml\n")
		require.NoError(t, os.WriteFile(filepath.Join(basePath, "controls.yml"), []byte("enable_profile_validation: false\n"), 0o644))
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "enable_profile_validation can only be configured in the global configuration")
	})

	t.Run("accepted in a global referenced controls file", func(t *testing.T) {
		t.Parallel()
		path, basePath := createTempFile(t, "", getGlobalConfig([]string{"controls"})+"controls:\n  path: ./controls.yml\n")
		require.NoError(t, os.WriteFile(filepath.Join(basePath, "controls.yml"), []byte("enable_profile_validation: false\n"), 0o644))
		gitops, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.NoError(t, err)
		assert.Equal(t, false, gitops.Controls.EnableProfileValidation)
	})
}

func TestGitOpsOnlyAllowAndroidZeroTouchEnrollment(t *testing.T) {
	t.Parallel()

	const controls = "controls:\n  only_allow_android_zero_touch_enrollment: true\n"
	const globalOnlyErr = "only_allow_android_zero_touch_enrollment can only be configured in the global configuration"

	t.Run("parsed in global config", func(t *testing.T) {
		t.Parallel()
		path, basePath := createTempFile(t, "", getGlobalConfig([]string{"controls"})+controls)
		gitops, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.NoError(t, err)
		assert.Equal(t, true, gitops.Controls.OnlyAllowAndroidZeroTouchEnrollment)
		assert.True(t, gitops.Controls.Set())
	})

	t.Run("nil when omitted", func(t *testing.T) {
		t.Parallel()
		path, basePath := createTempFile(t, "", getGlobalConfig(nil))
		gitops, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.NoError(t, err)
		assert.Nil(t, gitops.Controls.OnlyAllowAndroidZeroTouchEnrollment)
	})

	t.Run("accepted in unassigned.yml", func(t *testing.T) {
		t.Parallel()
		config := getTeamConfig([]string{"name", "settings", "controls"}) + "name: Unassigned\n" + controls
		path, basePath := createNamedFileOnTempDir(t, "unassigned.yml", config)
		gitops, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.NoError(t, err)
		assert.Equal(t, true, gitops.Controls.OnlyAllowAndroidZeroTouchEnrollment)
		assert.True(t, gitops.Controls.Set())
	})

	t.Run("rejected in a specific fleet's file", func(t *testing.T) {
		t.Parallel()
		path, basePath := createTempFile(t, "", getTeamConfig([]string{"controls"})+controls)
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), globalOnlyErr)
	})

	t.Run("rejected in a specific fleet's file when false", func(t *testing.T) {
		t.Parallel()
		config := getTeamConfig([]string{"controls"}) + "controls:\n  only_allow_android_zero_touch_enrollment: false\n"
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), globalOnlyErr)
	})

	t.Run("rejected in a fleet's referenced controls file", func(t *testing.T) {
		t.Parallel()
		path, basePath := createTempFile(t, "", getTeamConfig([]string{"controls"})+"controls:\n  path: ./controls.yml\n")
		require.NoError(t, os.WriteFile(filepath.Join(basePath, "controls.yml"), []byte("only_allow_android_zero_touch_enrollment: true\n"), 0o644))
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), globalOnlyErr)
	})
}

func TestUnknownKeyDetection(t *testing.T) {
	t.Parallel()

	t.Run("unknown key in controls", func(t *testing.T) {
		t.Parallel()
		config := `
name: TeamName
settings:
  secrets:
agent_options:
controls:
  macos_updates:
    minimum_version: "14.0"
    deadline: "2024-01-01"
  unknown_control_field: true
reports:
policies:
software:
`
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown_control_field")
	})

	t.Run("unknown key in controls macos_updates (any-field)", func(t *testing.T) {
		t.Parallel()
		config := `
name: TeamName
settings:
  secrets:
agent_options:
controls:
  macos_updates:
    minimum_version: "14.0"
    deadlinee: "2024-01-01"
reports:
policies:
software:
`
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "deadlinee")
		assert.Contains(t, err.Error(), `did you mean "deadline"?`)
		assert.Contains(t, err.Error(), "controls.macos_updates")
	})

	t.Run("unknown key in query entry", func(t *testing.T) {
		t.Parallel()
		config := `
name: TeamName
settings:
  secrets:
agent_options:
controls:
reports:
  - name: test_query
    query: SELECT 1;
    unknown_query_field: true
policies:
software:
`
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown_query_field")
	})

	t.Run("unknown key in policy entry", func(t *testing.T) {
		t.Parallel()
		config := `
name: TeamName
settings:
  secrets:
agent_options:
controls:
reports:
policies:
  - name: test_policy
    query: SELECT 1;
    unknown_policy_field: true
software:
`
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown_policy_field")
	})

	t.Run("unknown key in label entry", func(t *testing.T) {
		t.Parallel()
		config := `
name: TeamName
settings:
  secrets:
agent_options:
controls:
labels:
  - name: test_label
    query: SELECT 1
    label_membership_type: dynamic
    unknown_label_field: true
reports:
policies:
software:
`
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown_label_field")
	})

	t.Run("unknown key in software section", func(t *testing.T) {
		t.Parallel()
		config := `
name: TeamName
settings:
  secrets:
agent_options:
controls:
reports:
policies:
software:
  unknown_software_field: true
`
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown_software_field")
	})

	t.Run("multiple unknown keys reported at once", func(t *testing.T) {
		t.Parallel()
		config := `
name: TeamName
settings:
  secrets:
agent_options:
controls:
  bad_control_key: true
reports:
  - name: test_query
    query: SELECT 1;
    bad_query_key: true
policies:
  - name: test_policy
    query: SELECT 1;
    bad_policy_key: true
software:
`
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "bad_control_key")
		assert.Contains(t, err.Error(), "bad_query_key")
		assert.Contains(t, err.Error(), "bad_policy_key")
	})

	t.Run("multiple unknown keys within a single section", func(t *testing.T) {
		t.Parallel()
		config := `
name: TeamName
settings:
  secrets:
agent_options:
controls:
  macos_updates:
    minimum_version: "14.0"
    deadlinee: "2024-01-01"
    update_new_hostss: true
  bad_control_key: true
reports:
policies:
software:
`
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "deadlinee")
		assert.Contains(t, err.Error(), "update_new_hostss")
		assert.Contains(t, err.Error(), "bad_control_key")
	})

	t.Run("valid config no unknown key errors", func(t *testing.T) {
		t.Parallel()
		config := `
name: TeamName
settings:
  secrets:
agent_options:
controls:
  macos_updates:
    minimum_version: "14.0"
    deadline: "2024-01-01"
reports:
  - name: test_query
    query: SELECT 1;
    interval: 3600
policies:
  - name: test_policy
    query: SELECT 1;
    description: A test policy
software:
`
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.NoError(t, err)
	})

	t.Run("allow-unknown-keys option logs instead of erroring", func(t *testing.T) {
		t.Parallel()
		config := `
name: TeamName
settings:
  secrets:
agent_options:
controls:
  unknown_control_field: true
reports:
policies:
software:
`
		path, basePath := createTempFile(t, "", config)
		var logMessages []string
		sawExpectErrorMsg := false
		logFn := func(format string, a ...any) {
			msg := fmt.Sprintf(format, a...)
			if strings.Contains(msg, "unknown_control_field") {
				sawExpectErrorMsg = true
			}
			logMessages = append(logMessages, msg)
		}
		_, err := GitOpsFromFile(path, basePath, premiumAppConfig(), logFn, GitOpsOptions{AllowUnknownKeys: true, RootDir: basePath})
		require.NoError(t, err)
		// Should have logged a warning about the unknown key
		require.NotEmpty(t, logMessages)
		assert.True(t, sawExpectErrorMsg, "expected warning about unknown_control_field in log messages: %v", logMessages)
	})

	t.Run("removed keys fail even when unknown keys are allowed", func(t *testing.T) {
		t.Parallel()
		fleetFile := func(controls, settings string) string {
			return "name: TeamName\nsettings:\n  secrets:\n" + settings + "agent_options:\ncontrols:\n" + controls + "reports:\npolicies:\nsoftware:\n"
		}
		globalFile := func(mdm string) string {
			return "org_settings:\n  server_settings:\n    server_url: https://fleet.example.com\n" +
				"  org_info:\n    org_name: Test Org\n  secrets:\n  mdm:\n" + mdm +
				"controls:\nagent_options:\nreports:\npolicies:\n"
		}
		orgInfoFile := func(orgInfo string) string {
			return "org_settings:\n  server_settings:\n    server_url: https://fleet.example.com\n" +
				"  org_info:\n    org_name: Test Org\n" + orgInfo + "  secrets:\n" +
				"controls:\nagent_options:\nreports:\npolicies:\n"
		}
		scriptsDisabledFile := func(serverSettings string) string {
			return "org_settings:\n  server_settings:\n    server_url: https://fleet.example.com\n" + serverSettings +
				"  org_info:\n    org_name: Test Org\n  secrets:\n" +
				"controls:\nagent_options:\nreports:\npolicies:\n"
		}
		for _, tc := range []struct {
			name, file, config string
			// other files next to it, by name
			extra map[string]string
			want  []string
			// a differently cased parent is also reported as unknown
			alsoUnknown bool
		}{
			{
				name: "fleet controls", file: "workstations.yml",
				config: fleetFile("  enable_recovery_lock_password: true\n"+
					"  windows_enabled_and_configured: true\n  windows_migration_enabled: false\n"+
					"  setup_experience:\n    require_all_software_macos: true\n    require_all_software_windows: false\n", ""),
				want: []string{
					`The "controls.enable_recovery_lock_password" key is not available anymore. What to use instead: https://fleetdm.com/learn-more-about/fleet-5-upgrade`,
					// the path names the parent by its current name, not the file's alias
					`The "controls.setup_experience.require_all_software_macos" key is not available anymore.`,
					`The "controls.setup_experience.require_all_software_windows" key is not available anymore.`,
					`The "controls.windows_enabled_and_configured" key is not available anymore.`,
					`The "controls.windows_migration_enabled" key is not available anymore.`,
				},
			},
			{
				// GitOps used to match keys in any letter case, so these once set the setting.
				// The message names the registered key.
				name: "fleet controls in another letter case", file: "workstations.yml",
				config: fleetFile("  Enable_Recovery_Lock_Password: true\n"+
					"  Windows_Enabled_And_Configured: true\n  WINDOWS_MIGRATION_ENABLED: true\n"+
					"  setup_experience:\n    REQUIRE_ALL_SOFTWARE_MACOS: true\n", ""),
				want: []string{
					`The "controls.enable_recovery_lock_password" key is not available anymore.`,
					`The "controls.setup_experience.require_all_software_macos" key is not available anymore.`,
					`The "controls.windows_enabled_and_configured" key is not available anymore.`,
					`The "controls.windows_migration_enabled" key is not available anymore.`,
				},
			},
			{
				// the block under a differently cased parent still decodes, so its old keys must not slip through
				name: "fleet controls parent in another letter case", file: "workstations.yml",
				config: fleetFile("  Setup_Experience:\n    require_all_software_macos: true\n    require_all_software_windows: true\n", ""),
				want: []string{
					`The "controls.setup_experience.require_all_software_macos" key is not available anymore.`,
					`The "controls.setup_experience.require_all_software_windows" key is not available anymore.`,
				},
				alsoUnknown: true,
			},
			{
				name: "controls file parent in another letter case", file: "workstations.yml",
				config:      fleetFile("  path: ./controls.yml\n", ""),
				extra:       map[string]string{"controls.yml": "Setup_Experience:\n  require_all_software_macos: true\n"},
				want:        []string{`The "controls.setup_experience.require_all_software_macos" key is not available anymore.`},
				alsoUnknown: true,
			},
			{
				name: "unassigned parent with a Unicode case variant", file: "unassigned.yml",
				config:      "name: Unassigned\ncontrols:\n  ſetup_experience:\n    require_all_software_windows: true\npolicies:\nsoftware:\n",
				want:        []string{`The "controls.setup_experience.require_all_software_windows" key is not available anymore.`},
				alsoUnknown: true,
			},
			{
				name: "fleet settings in another letter case", file: "workstations.yml",
				config: fleetFile("", "  mdm:\n    Enable_Recovery_Lock_Password: true\n"),
				want:   []string{`The "settings.mdm.enable_recovery_lock_password" key is not available anymore.`},
			},
			{
				name: "org_settings", file: "default.yml",
				config: globalFile("    windows_enabled_and_configured: true\n    windows_migration_enabled: true\n"),
				want: []string{
					`The "org_settings.mdm.windows_enabled_and_configured" key is not available anymore.`,
					`The "org_settings.mdm.windows_migration_enabled" key is not available anymore.`,
				},
			},
			{
				name: "org_settings scripts_disabled set to true", file: "default.yml",
				config: scriptsDisabledFile("    scripts_disabled: true\n"),
				want:   []string{`The "org_settings.server_settings.scripts_disabled" key is not available anymore.`},
			},
			{
				name: "org_settings scripts_disabled in another letter case", file: "default.yml",
				config: scriptsDisabledFile("    Scripts_Disabled: true\n"),
				want:   []string{`The "org_settings.server_settings.scripts_disabled" key is not available anymore.`},
			},
			{
				name: "org_settings features detail_query_overrides", file: "default.yml",
				config: orgInfoFile("  features:\n    detail_query_overrides:\n      users: null\n"),
				want: []string{
					`The "org_settings.features.detail_query_overrides" key is not available anymore. What to use instead: https://fleetdm.com/learn-more-about/fleet-5-upgrade`,
				},
			},
			{
				name: "fleet settings features detail_query_overrides", file: "workstations.yml",
				config: fleetFile("", "  features:\n    Detail_Query_Overrides:\n      users: null\n"),
				want:   []string{`The "settings.features.detail_query_overrides" key is not available anymore.`},
			},
			{
				name: "org_settings report server settings", file: "default.yml",
				config: scriptsDisabledFile("    live_query_disabled: false\n    query_reports_disabled: true\n    Query_Report_Cap: 2000\n"),
				want: []string{
					`The "org_settings.server_settings.live_query_disabled" key is not available anymore. What to use instead: https://fleetdm.com/learn-more-about/fleet-5-upgrade`,
					`The "org_settings.server_settings.query_reports_disabled" key is not available anymore.`,
					`The "org_settings.server_settings.query_report_cap" key is not available anymore.`,
				},
			},
			{
				name: "org_settings report server settings with the new names too", file: "default.yml",
				config: scriptsDisabledFile("    query_report_cap: 2000\n    report_cap: 2000\n"),
				want:   []string{`The "org_settings.server_settings.query_report_cap" key is not available anymore.`},
			},
			{
				name: "org_settings file with scripts_disabled set to true", file: "default.yml",
				config: "org_settings:\n  path: ./org-settings.yml\ncontrols:\nagent_options:\nreports:\npolicies:\n",
				extra: map[string]string{"org-settings.yml": "server_settings:\n  server_url: https://fleet.example.com\n  scripts_disabled: true\n" +
					"org_info:\n  org_name: Test Org\nsecrets:\n"},
				want: []string{`in "./org-settings.yml": The "org_settings.server_settings.scripts_disabled" key is not available anymore.`},
			},
			{
				name: "org_settings org_info logo URLs", file: "default.yml",
				config: orgInfoFile("    org_logo_url: https://example.com/dark.png\n    org_logo_url_light_background: https://example.com/light.png\n"),
				want: []string{
					`The "org_settings.org_info.org_logo_url" key is not available anymore. What to use instead: https://fleetdm.com/learn-more-about/fleet-5-upgrade`,
					`The "org_settings.org_info.org_logo_url_light_background" key is not available anymore.`,
				},
			},
			{
				name: "org_settings org_info logo URLs next to their replacements", file: "default.yml",
				config: orgInfoFile("    org_logo_url: https://example.com/dark.png\n    org_logo_url_dark_mode: https://example.com/dark.png\n" +
					"    Org_Logo_URL_Light_Background: \"\"\n    org_logo_url_light_mode: \"\"\n"),
				want: []string{
					`The "org_settings.org_info.org_logo_url" key is not available anymore.`,
					`The "org_settings.org_info.org_logo_url_light_background" key is not available anymore.`,
				},
			},
			{
				name: "org_settings file with org_info logo URL", file: "default.yml",
				config: "org_settings:\n  path: ./org-settings.yml\ncontrols:\nagent_options:\nreports:\npolicies:\n",
				extra: map[string]string{"org-settings.yml": "server_settings:\n  server_url: https://fleet.example.com\n" +
					"org_info:\n  org_name: Test Org\n  org_logo_url: https://example.com/dark.png\nsecrets:\n"},
				want: []string{`in "./org-settings.yml": The "org_settings.org_info.org_logo_url" key is not available anymore.`},
			},
			{
				name: "org_settings in another letter case", file: "default.yml",
				config: globalFile("    ENABLE_RECOVERY_LOCK_PASSWORD: true\n    Windows_Enabled_And_Configured: true\n"),
				want: []string{
					`The "org_settings.mdm.enable_recovery_lock_password" key is not available anymore.`,
					`The "org_settings.mdm.windows_enabled_and_configured" key is not available anymore.`,
				},
			},
			{
				name: "fleet controls settings containers", file: "workstations.yml",
				config: fleetFile("  macos_settings:\n    enable_disk_encryption: true\n"+
					"  windows_settings:\n    custom_settings:\n      - path: ./a.xml\n"+
					"  android_settings:\n    Custom_Settings:\n      - path: ./a.json\n", ""),
				want: []string{
					`The "controls.macos_settings" key is not available anymore. What to use instead: https://fleetdm.com/learn-more-about/fleet-5-upgrade`,
					`The "controls.windows_settings.custom_settings" key is not available anymore.`,
					`The "controls.android_settings.custom_settings" key is not available anymore.`,
				},
			},
			{
				name: "fleet controls apple_settings profiles", file: "workstations.yml",
				config: fleetFile("  apple_settings:\n    custom_settings:\n      - path: ./a.mobileconfig\n", ""),
				want:   []string{`The "controls.apple_settings.custom_settings" key is not available anymore.`},
			},
			{
				name: "controls file", file: "workstations.yml",
				config: fleetFile("  path: ./controls.yml\n", ""),
				extra: map[string]string{
					"controls.yml": "macos_settings:\n  custom_settings:\n",
				},
				want: []string{`The "controls.macos_settings" key is not available anymore.`},
			},
			{
				name: "fleet settings", file: "workstations.yml",
				config: fleetFile("", "  mdm:\n    macos_settings:\n      enable_disk_encryption: true\n"),
				want:   []string{`The "settings.mdm.macos_settings" key is not available anymore.`},
			},
			{
				name: "org_settings", file: "default.yml",
				config: globalFile("    macos_settings:\n      enable_disk_encryption: true\n"),
				want:   []string{`The "org_settings.mdm.macos_settings" key is not available anymore.`},
			},
		} {
			for _, allowUnknown := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s allow unknown keys %t", tc.name, allowUnknown), func(t *testing.T) {
					t.Parallel()
					path, basePath := createNamedFileOnTempDir(t, tc.file, tc.config)
					for name, contents := range tc.extra {
						require.NoError(t, os.WriteFile(filepath.Join(basePath, name), []byte(contents), 0o644))
					}
					_, err := GitOpsFromFile(path, basePath, premiumAppConfig(), nopLogf, GitOpsOptions{AllowUnknownKeys: allowUnknown, RootDir: basePath})
					require.Error(t, err)
					for _, want := range tc.want {
						if tc.extra == nil {
							want = `in "` + path + `": ` + want
						}
						assert.Contains(t, err.Error(), want)
					}
					if !tc.alsoUnknown {
						assert.NotContains(t, err.Error(), "unknown key")
					}
				})
			}
		}
	})

	t.Run("removed scripts_disabled set to false logs a warning", func(t *testing.T) {
		t.Parallel()
		orgSettings := "server_settings:\n  server_url: https://fleet.example.com\n  scripts_disabled: false\norg_info:\n  org_name: Test Org\nsecrets:\n"
		for _, tc := range []struct {
			name, config, orgSettingsFile string
		}{
			{
				name: "inline",
				config: "org_settings:\n  server_settings:\n    server_url: https://fleet.example.com\n    scripts_disabled: false\n" +
					"  org_info:\n    org_name: Test Org\n  secrets:\ncontrols:\nagent_options:\nreports:\npolicies:\n",
			},
			{
				name:            "org_settings file",
				config:          "org_settings:\n  path: ./org-settings.yml\ncontrols:\nagent_options:\nreports:\npolicies:\n",
				orgSettingsFile: orgSettings,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				path, basePath := createNamedFileOnTempDir(t, "default.yml", tc.config)
				warningFile := path
				if tc.orgSettingsFile != "" {
					require.NoError(t, os.WriteFile(filepath.Join(basePath, "org-settings.yml"), []byte(tc.orgSettingsFile), 0o644))
					warningFile = "./org-settings.yml"
				}
				var logMessages []string
				logFn := func(format string, a ...any) { logMessages = append(logMessages, fmt.Sprintf(format, a...)) }

				// parse the file, it should succeed and log the removal message as a warning
				result, err := parseGitOpsFile(path, basePath, premiumAppConfig(), logFn)
				require.NoError(t, err)
				require.Contains(t, logMessages, `[!] in "`+warningFile+`": The "org_settings.server_settings.scripts_disabled" key is not available anymore. `+
					"What to use instead: https://fleetdm.com/learn-more-about/fleet-5-upgrade\n")

				// read the parsed org settings, the removed key should be dropped and the rest kept
				serverSettings, ok := result.OrgSettings["server_settings"].(map[string]any)
				require.True(t, ok)
				require.NotContains(t, serverSettings, "scripts_disabled")
				require.Equal(t, "https://fleet.example.com", serverSettings["server_url"])
			})
		}
	})

	t.Run("unknown key in controls on no-team path", func(t *testing.T) {
		t.Parallel()
		config := `
name: Unassigned
controls:
  unknown_control_field: true
policies:
`
		path, basePath := createNamedFileOnTempDir(t, "unassigned.yml", config)
		_, err := parseGitOpsFile(path, basePath, nil, nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown_control_field")
	})

	t.Run("unknown key in software package array via path", func(t *testing.T) {
		t.Parallel()
		config := getTeamConfig([]string{"software"})
		config += `
software:
  packages:
    - path: pkgs.yml
`
		path, basePath := createTempFile(t, "", config)
		pkgYAML := `
- url: https://example.com/pkg.pkg
  hash_sha256: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
  unknown_array_field: bad
`
		require.NoError(t, os.WriteFile(filepath.Join(basePath, "pkgs.yml"), []byte(pkgYAML), 0o644))
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown_array_field")
	})

	t.Run("unknown key in org_settings", func(t *testing.T) {
		t.Parallel()
		config := `
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_name: Test Org
  unknown_org_field: true
  secrets:
controls:
agent_options:
reports:
policies:
`
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, nil, nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown_org_field")
	})

	t.Run("unknown nested key in org_settings", func(t *testing.T) {
		t.Parallel()
		config := `
org_settings:
  server_settings:
    server_url: https://fleet.example.com
    unknown_server_field: true
  org_info:
    contact_url: https://example.com/contact
    org_name: Test Org
  secrets:
controls:
agent_options:
reports:
policies:
`
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, nil, nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), `unknown key "org_settings.server_settings.unknown_server_field"`)
	})

	t.Run("unknown key in org_settings with typo suggestion", func(t *testing.T) {
		t.Parallel()
		config := `
org_settings:
  server_settigns:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_name: Test Org
  secrets:
controls:
agent_options:
reports:
policies:
`
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, nil, nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "org_settings.server_settigns")
		assert.Contains(t, err.Error(), `did you mean "server_settings"?`)
	})

	t.Run("unknown key in fleet settings", func(t *testing.T) {
		t.Parallel()
		config := `
name: FleetName
settings:
  secrets:
  unknown_fleet_field: true
agent_options:
controls:
reports:
policies:
software:
`
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown_fleet_field")
	})

	t.Run("unknown nested key in fleet settings webhook_settings", func(t *testing.T) {
		t.Parallel()
		config := `
name: FleetName
settings:
  secrets:
  webhook_settings:
    unknown_webhook_field: true
agent_options:
controls:
reports:
policies:
software:
`
		path, basePath := createTempFile(t, "", config)
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), `unknown key "settings.webhook_settings.unknown_webhook_field"`)
	})

	t.Run("unknown key in org_settings via path", func(t *testing.T) {
		t.Parallel()
		config := `
org_settings:
  path: org_settings.yml
controls:
agent_options:
reports:
policies:
`
		path, basePath := createTempFile(t, "", config)
		orgSettingsYAML := `
server_settings:
  server_url: https://fleet.example.com
org_info:
  contact_url: https://example.com/contact
  org_name: Test Org
unknown_org_path_field: true
secrets:
`
		require.NoError(t, os.WriteFile(filepath.Join(basePath, "org_settings.yml"), []byte(orgSettingsYAML), 0o644))
		_, err := parseGitOpsFile(path, basePath, nil, nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), `unknown key "org_settings.unknown_org_path_field" in "org_settings.yml"`)
	})

	t.Run("unknown key in fleet settings via path", func(t *testing.T) {
		t.Parallel()
		config := `
name: FleetName
settings:
  path: fleet_settings.yml
agent_options:
controls:
reports:
policies:
software:
`
		path, basePath := createTempFile(t, "", config)
		fleetSettingsYAML := `
secrets:
unknown_fleet_path_field: true
`
		require.NoError(t, os.WriteFile(filepath.Join(basePath, "fleet_settings.yml"), []byte(fleetSettingsYAML), 0o644))
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), `unknown key "settings.unknown_fleet_path_field" in "fleet_settings.yml"`)
	})

	t.Run("unknown key in policy install_software package_path", func(t *testing.T) {
		t.Parallel()
		config := getTeamConfig([]string{"policies", "software"})
		config += `
software:
  packages:
    - url: https://example.com/pkg.pkg
      hash_sha256: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
policies:
  - name: Test policy
    query: SELECT 1;
    install_software:
      package_path: pkg.yml
`
		path, basePath := createTempFile(t, "", config)
		pkgYAML := `
- url: https://example.com/pkg.pkg
  hash_sha256: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
  unknown_policy_pkg_field: bad
`
		require.NoError(t, os.WriteFile(filepath.Join(basePath, "pkg.yml"), []byte(pkgYAML), 0o644))
		_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown_policy_pkg_field")
	})
}

// TestControlsAppleSettingsAssets verifies that controls.apple_settings.assets
// are parsed like profiles: paths are resolved and any Fleet secrets referenced
// in the asset files are collected.
func TestControlsAppleSettingsAssets(t *testing.T) {
	t.Setenv("FLEET_SECRET_WALLPAPER", "s3cret")

	dir := t.TempDir()
	assetsDir := filepath.Join(dir, "lib", "assets")
	require.NoError(t, os.MkdirAll(assetsDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(assetsDir, "wallpaper.json"),
		[]byte(`{"Type":"com.apple.asset.data","Identifier":"com.example.wallpaper","Payload":{"Reference":{"DataURL":"https://example.com/$FLEET_SECRET_WALLPAPER"}}}`), 0o644))

	config := `
controls:
  apple_settings:
    assets:
      - path: ./lib/assets/wallpaper.json
reports:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: Test Org
  secrets:
`
	yamlPath := filepath.Join(dir, "gitops.yml")
	require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

	gitops, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
	require.NoError(t, err)

	macSettings, ok := gitops.Controls.MacOSSettings.(fleet.GitOpsMacOSSettings)
	require.True(t, ok, "apple_settings not parsed")
	require.Len(t, macSettings.Assets, 1)
	require.True(t, filepath.IsAbs(macSettings.Assets[0].Path), "asset path should be resolved to absolute")
	require.Contains(t, gitops.FleetSecrets, "FLEET_SECRET_WALLPAPER")
}

// TestControlsNewKeyNames verifies that the new multi-platform key names
// (apple_settings, setup_experience, configuration_profiles, apple_setup_assistant,
// macos_bootstrap_package, apple_enable_release_device_manually, macos_script, macos_manual_agent_install)
// are accepted in controls parsing and produce the same result as the old names.
func TestControlsNewKeyNames(t *testing.T) {
	t.Parallel()

	// Test with inline controls using new key names
	t.Run("inline_new_names", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		profileDir := filepath.Join(dir, "lib")
		require.NoError(t, os.Mkdir(profileDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(profileDir, "macos-password.mobileconfig"), []byte(emptyMCProfile), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(profileDir, "windows-screenlock.xml"), []byte("<xml/>"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(profileDir, "collect-fleetd-logs.sh"), []byte("#!/bin/bash"), 0o644))

		config := `
controls:
  apple_settings:
    configuration_profiles:
      - path: ./lib/macos-password.mobileconfig
  windows_settings:
    configuration_profiles:
      - path: ./lib/windows-screenlock.xml
  scripts:
    - path: ./lib/collect-fleetd-logs.sh
  enable_disk_encryption: true
  setup_experience:
    macos_bootstrap_package: null
    enable_end_user_authentication: false
    apple_setup_assistant: null
    apple_enable_release_device_manually: null
    macos_manual_agent_install: null
  macos_updates:
    deadline: null
    minimum_version: null
  windows_mdm_enabled: true
reports:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: Test Org
  secrets:
`
		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

		gitops, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
		require.NoError(t, err)

		// Verify controls parsed correctly with new key names
		require.Equal(t, true, gitops.Controls.WindowsEnabledAndConfigured)
		macSettings, ok := gitops.Controls.MacOSSettings.(fleet.GitOpsMacOSSettings)
		require.True(t, ok, "macos_settings (via apple_settings) not parsed")
		require.Len(t, macSettings.CustomSettings, 1)

		winSettings, ok := gitops.Controls.WindowsSettings.(fleet.GitOpsWindowsSettings)
		require.True(t, ok, "windows_settings not parsed")
		require.True(t, winSettings.CustomSettings.Valid)
		require.Len(t, winSettings.CustomSettings.Value, 1)

		require.NotNil(t, gitops.Controls.MacOSSetup, "setup_experience not parsed")

		diskEnc, ok := gitops.Controls.EnableDiskEncryption.(bool)
		require.True(t, ok)
		require.True(t, diskEnc)
	})

	// Test with external controls file using new key names
	t.Run("external_file_new_names", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		profileDir := filepath.Join(dir, "lib")
		require.NoError(t, os.Mkdir(profileDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(profileDir, "macos-password.mobileconfig"), []byte(emptyMCProfile), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(profileDir, "windows-screenlock.xml"), []byte("<xml/>"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(profileDir, "collect-fleetd-logs.sh"), []byte("#!/bin/bash"), 0o644))

		controlsYAML := `
apple_settings:
  configuration_profiles:
    - path: ./lib/macos-password.mobileconfig
windows_settings:
  configuration_profiles:
    - path: ./lib/windows-screenlock.xml
scripts:
  - path: ./lib/collect-fleetd-logs.sh
enable_disk_encryption: true
setup_experience:
  macos_bootstrap_package: null
  enable_end_user_authentication: false
  apple_setup_assistant: null
  apple_enable_release_device_manually: null
  macos_manual_agent_install: null
macos_updates:
  deadline: null
  minimum_version: null
windows_mdm_enabled: true
`
		controlsPath := filepath.Join(dir, "controls.yml")
		require.NoError(t, os.WriteFile(controlsPath, []byte(controlsYAML), 0o644))

		config := `
controls:
  path: ./controls.yml
reports:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: Test Org
  secrets:
`
		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

		gitops, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
		require.NoError(t, err)

		// Verify controls parsed correctly from external file with new key names
		require.Equal(t, true, gitops.Controls.WindowsEnabledAndConfigured)
		macSettings, ok := gitops.Controls.MacOSSettings.(fleet.GitOpsMacOSSettings)
		require.True(t, ok, "macos_settings (via apple_settings in external file) not parsed")
		require.Len(t, macSettings.CustomSettings, 1)

		winSettings, ok := gitops.Controls.WindowsSettings.(fleet.GitOpsWindowsSettings)
		require.True(t, ok, "windows_settings not parsed")
		require.True(t, winSettings.CustomSettings.Valid)
		require.Len(t, winSettings.CustomSettings.Value, 1)

		require.NotNil(t, gitops.Controls.MacOSSetup, "setup_experience in external file not parsed")
	})

	// Test that duplicate settings with old and new key names produce an error
}

// TestAppleBusinessKeyRename verifies that the new mdm.apple_business key is
// accepted in org_settings, that the deprecated mdm.apple_business_manager key
// still works, and that specifying both raises a conflict error.
func TestAppleBusinessKeyRename(t *testing.T) {
	t.Parallel()

	baseConfig := func(mdmSection string) string {
		return `
controls:
reports:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_name: Test Org
  secrets:
  mdm:` + mdmSection + `
`
	}

	t.Run("new_key_accepted", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		yaml := baseConfig(`
    apple_business:
      - organization_name: Test Org
        macos_fleet: "Workstations"
        ios_fleet: "Phones"
        ipados_fleet: "Tablets"`)
		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte(yaml), 0o644))

		_, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
		require.NoError(t, err)
	})

	t.Run("old_key_rejected", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		yaml := baseConfig(`
    apple_business_manager:
      - organization_name: Test Org
        macos_fleet: "Workstations"`)
		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte(yaml), 0o644))

		_, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
		require.Error(t, err)
		require.Contains(t, err.Error(), `The "org_settings.mdm.apple_business_manager" key is not available anymore`)
	})
}

// TestRemovedTeamKeys checks that the team-related keys removed in Fleet 5 fail with their message and the file name, and that every
// removed key in a file is reported in one run.
func TestRemovedTeamKeys(t *testing.T) {
	t.Parallel()

	globalConfig := func(mdmSection string) string {
		return `
controls:
reports:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_name: Test Org
  secrets:
  mdm:` + mdmSection + `
`
	}
	removed := func(path string) string {
		entry, ok := removednames.Find(removednames.KindYAMLKey, path, "")
		require.True(t, ok, path)
		return entry.Message()
	}
	for _, key := range RemovedGitOpsKeys {
		removed(key.OldPath)
	}
	const abmPath = "org_settings.mdm.apple_business[]."

	tests := []struct {
		name string
		yaml string
		want []string
	}{
		{"team_settings", "name: Workstations\nteam_settings:\n  secrets:\n    - secret: abc\n", []string{removed("team_settings")}},
		{"ABM and VPP keys", globalConfig(`
    apple_business:
      - organization_name: Test Org
        macos_team: Workstations
        ios_team: Phones
        ipados_team: Tablets
        byod_team: Personal
    volume_purchasing_program:
      - location: Earth
        teams: [Workstations]`), []string{
			removed(abmPath + "macos_team"), removed(abmPath + "ios_team"), removed(abmPath + "ipados_team"), removed(abmPath + "byod_team"),
			removed("org_settings.mdm.volume_purchasing_program[].teams"),
		}},
		{"new keys are accepted", globalConfig(`
    apple_business:
      - organization_name: Test Org
        macos_fleet: Workstations
    volume_purchasing_program:
      - location: Earth
        fleets: [Workstations]`), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			yamlPath := filepath.Join(dir, "gitops.yml")
			require.NoError(t, os.WriteFile(yamlPath, []byte(tt.yaml), 0o644))

			_, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
			if len(tt.want) == 0 {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			for _, message := range tt.want {
				assert.ErrorContains(t, err, yamlPath+": "+message)
			}
		})
	}

	// The file that org_settings references is parsed on its own, so it is checked on its own and the error names it.
	t.Run("keys in a file-backed org_settings", func(t *testing.T) {
		dir := t.TempDir()
		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte("controls:\nreports:\npolicies:\nagent_options:\norg_settings:\n  path: org.yml\n"), 0o644))
		orgFile := `
server_settings:
  server_url: https://fleet.example.com
org_info:
  contact_url: https://example.com/contact
  org_name: Test Org
secrets:
mdm:
  apple_business:
    - organization_name: Test Org
      macos_team: Workstations
  volume_purchasing_program:
    - location: Earth
      teams: [Workstations]
`
		require.NoError(t, os.WriteFile(filepath.Join(dir, "org.yml"), []byte(orgFile), 0o644))

		_, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
		require.Error(t, err)
		require.ErrorContains(t, err, "org.yml: "+removed(abmPath+"macos_team"))
		require.ErrorContains(t, err, "org.yml: "+removed("org_settings.mdm.volume_purchasing_program[].teams"))
	})
}

// TestSetupExperienceSoftwareDeprecation verifies that supplying a list of
// software under `controls.setup_experience.software` emits a deprecation
// warning steering users toward the per-item `setup_experience: true` form.
func TestSetupExperienceSoftwareDeprecation(t *testing.T) {
	t.Parallel()

	t.Run("warning_emitted_when_setup_experience_software_set", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "installer.pkg"), []byte("test"), 0o644))

		config := `
reports:
policies:
agent_options:
software:
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: Test Org
  secrets:
controls:
  setup_experience:
    software:
      - package_path: ./installer.pkg
      - app_store_id: "1091189122"
`
		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

		var logs strings.Builder
		logFn := func(format string, a ...any) {
			logs.WriteString(fmt.Sprintf(format, a...))
		}

		_, err := parseGitOpsFile(yamlPath, dir, nil, logFn)
		require.NoError(t, err)
		assert.Contains(t, logs.String(), "'controls.setup_experience.software' is deprecated")
		assert.Contains(t, logs.String(), "setup_experience: true")
	})

	t.Run("no_warning_when_setup_experience_software_unset", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		config := `
reports:
policies:
agent_options:
software:
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: Test Org
  secrets:
controls:
  setup_experience:
    enable_end_user_authentication: false
`
		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

		var logs strings.Builder
		logFn := func(format string, a ...any) {
			logs.WriteString(fmt.Sprintf(format, a...))
		}

		_, err := parseGitOpsFile(yamlPath, dir, nil, logFn)
		require.NoError(t, err)
		assert.NotContains(t, logs.String(), "'controls.setup_experience.software' is deprecated")
	})

	t.Run("no_warning_when_setup_experience_software_empty", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		config := `
reports:
policies:
agent_options:
software:
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: Test Org
  secrets:
controls:
  setup_experience:
    software: []
`
		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

		var logs strings.Builder
		logFn := func(format string, a ...any) {
			logs.WriteString(fmt.Sprintf(format, a...))
		}

		_, err := parseGitOpsFile(yamlPath, dir, nil, logFn)
		require.NoError(t, err)
		assert.NotContains(t, logs.String(), "'controls.setup_experience.software' is deprecated")
	})
}

func TestSoftwarePackagesScriptPath(t *testing.T) {
	t.Parallel()
	appConfig := &fleet.EnrichedAppConfig{}
	appConfig.License = &fleet.LicenseInfo{
		Tier: fleet.TierPremium,
	}

	t.Run("valid_sh_script_path", func(t *testing.T) {
		config := getTeamConfig([]string{"software"})
		config += `
software:
  packages:
    - path: software/install-app.sh
      categories:
        - Utilities
      self_service: true
`
		path, basePath := createTempFile(t, "", config)

		err := file.Copy(
			filepath.Join("testdata", "software", "install-app.sh"),
			filepath.Join(basePath, "software", "install-app.sh"),
			os.FileMode(0o755),
		)
		require.NoError(t, err)

		result, err := parseGitOpsFile(path, basePath, appConfig, nopLogf)
		require.NoError(t, err)
		require.Len(t, result.Software.Packages, 1)
		assert.True(t, strings.HasSuffix(result.Software.Packages[0].InstallScript.Path, "install-app.sh"))
		assert.Equal(t, []string{"Utilities"}, result.Software.Packages[0].Categories.Value)
		assert.True(t, result.Software.Packages[0].SelfService)
		assert.Empty(t, result.Software.Packages[0].URL)
		assert.Empty(t, result.Software.Packages[0].SHA256)
	})

	t.Run("sh_script_with_shell_variables", func(t *testing.T) {
		config := getTeamConfig([]string{"software"})
		config += `
software:
  packages:
    - path: software/shell-vars.sh
      self_service: true
`
		path, basePath := createTempFile(t, "", config)

		// Create a script that uses standard shell variables (not set in CI env).
		_, expectedVarUnset := os.LookupEnv("SOMETHING_UNSET") // Make sure at least one is not set in the CI environment
		require.False(t, expectedVarUnset, "SOMETHING_UNSET should not be set in the test environment")
		scriptContent := []byte("#!/bin/bash\necho \"EUID=$EUID\"\necho \"USER=$USER\"\necho \"HOME=$HOME\"\necho \"SOMETHING_UNSET=$SOMETHING_UNSET\"\n")
		require.NoError(t, os.MkdirAll(filepath.Join(basePath, "software"), 0o755))                                  // nolint:gosec
		require.NoError(t, os.WriteFile(filepath.Join(basePath, "software", "shell-vars.sh"), scriptContent, 0o755)) // nolint:gosec

		// Shell variables must not be expanded by the gitops parser.
		result, err := parseGitOpsFile(path, basePath, appConfig, nopLogf)
		require.NoError(t, err)
		require.Len(t, result.Software.Packages, 1)
		assert.True(t, strings.HasSuffix(result.Software.Packages[0].InstallScript.Path, "shell-vars.sh"))
	})

	t.Run("valid_ps1_script_path", func(t *testing.T) {
		config := getTeamConfig([]string{"software"})
		config += `
software:
  packages:
    - path: software/install-app.ps1
      self_service: false
`
		path, basePath := createTempFile(t, "", config)

		// Copy the test script file
		err := file.Copy(
			filepath.Join("testdata", "software", "install-app.ps1"),
			filepath.Join(basePath, "software", "install-app.ps1"),
			os.FileMode(0o755),
		)
		require.NoError(t, err)

		result, err := parseGitOpsFile(path, basePath, appConfig, nopLogf)
		require.NoError(t, err)
		require.Len(t, result.Software.Packages, 1)
		assert.True(t, strings.HasSuffix(result.Software.Packages[0].InstallScript.Path, "install-app.ps1"))
	})

	t.Run("invalid_extension_error", func(t *testing.T) {
		config := getTeamConfig([]string{"software"})
		config += `
software:
  packages:
    - path: software/install-app.txt
`
		path, basePath := createTempFile(t, "", config)

		// Create a .txt file
		err := os.MkdirAll(filepath.Join(basePath, "software"), 0o755)
		require.NoError(t, err)
		err = os.WriteFile(filepath.Join(basePath, "software", "install-app.txt"), []byte("test"), 0o644)
		require.NoError(t, err)

		_, err = parseGitOpsFile(path, basePath, appConfig, nopLogf)
		assert.ErrorContains(t, err, "unsupported extension")
		assert.ErrorContains(t, err, "only .yml, .yaml, .sh, .ps1, or .py files are supported")
	})

	t.Run("script_with_team_options", func(t *testing.T) {
		config := getTeamConfig([]string{"software"})
		config += `
software:
  packages:
    - path: software/install-app.sh
      categories:
        - Browsers
        - Productivity
      self_service: true
      setup_experience: true
      labels_include_any:
        - include_label
`
		path, basePath := createTempFile(t, "", config)

		err := file.Copy(
			filepath.Join("testdata", "software", "install-app.sh"),
			filepath.Join(basePath, "software", "install-app.sh"),
			os.FileMode(0o755),
		)
		require.NoError(t, err)

		result, err := parseGitOpsFile(path, basePath, appConfig, nopLogf)
		require.NoError(t, err)
		require.Len(t, result.Software.Packages, 1)
		pkg := result.Software.Packages[0]
		assert.Equal(t, []string{"Browsers", "Productivity"}, pkg.Categories.Value)
		assert.True(t, pkg.SelfService)
		assert.True(t, pkg.InstallDuringSetup.Value)
		assert.Equal(t, []string{"include_label"}, pkg.LabelsIncludeAny)
	})

	t.Run("mixed_yaml_and_script_paths", func(t *testing.T) {
		config := getTeamConfig([]string{"software"})
		config += `
software:
  packages:
    - path: software/single-package.yml
    - path: software/install-app.sh
      self_service: true
`
		path, basePath := createTempFile(t, "", config)

		err := file.Copy(
			filepath.Join("testdata", "software", "single-package.yml"),
			filepath.Join(basePath, "software", "single-package.yml"),
			os.FileMode(0o755),
		)
		require.NoError(t, err)
		err = file.Copy(
			filepath.Join("testdata", "software", "install-app.sh"),
			filepath.Join(basePath, "software", "install-app.sh"),
			os.FileMode(0o755),
		)
		require.NoError(t, err)

		result, err := parseGitOpsFile(path, basePath, appConfig, nopLogf)
		require.NoError(t, err)
		require.Len(t, result.Software.Packages, 2)
		assert.NotEmpty(t, result.Software.Packages[0].SHA256)
		assert.True(t, strings.HasSuffix(result.Software.Packages[1].InstallScript.Path, "install-app.sh"))
		assert.True(t, result.Software.Packages[1].SelfService)
	})
}

func TestParsePolicyInstallSoftware(t *testing.T) {
	t.Parallel()

	teamName := "test-team"

	t.Run("wrapErrs prefixes errors", func(t *testing.T) {
		t.Parallel()

		var installSoftware optjson.BoolOr[*PolicyInstallSoftware]
		installSoftware.Other = &PolicyInstallSoftware{}

		policy := &Policy{
			GitOpsPolicySpec: GitOpsPolicySpec{
				PolicySpec:      fleet.PolicySpec{Name: "my policy"},
				InstallSoftware: installSoftware, // no package_path, app_store_id, or hash_sha256
			},
		}
		errs := parsePolicyInstallSoftware(testPathResolver(t, "."), ".", &teamName, policy, nil, nil, nil)
		require.Len(t, errs, 1)
		assert.Equal(t, errs[0].Error(), `failed to parse policy install_software "my policy": install_software must include either a package_path, an app_store_id, a hash_sha256 or a fleet_maintained_app_slug`)
	})

	t.Run("unknown key in package_path file", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		sha := "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
		content := fmt.Sprintf("- hash_sha256: %s\n  bad_field: oops\n", sha)
		path := filepath.Join(dir, "pkg.yml")
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))

		var installSoftware optjson.BoolOr[*PolicyInstallSoftware]
		installSoftware.Other = &PolicyInstallSoftware{PackagePath: path}

		policy := &Policy{
			GitOpsPolicySpec: GitOpsPolicySpec{
				PolicySpec:      fleet.PolicySpec{Name: "typo policy"},
				InstallSoftware: installSoftware,
			},
		}
		packages := []*fleet.SoftwarePackageSpec{{SHA256: sha}}
		errs := parsePolicyInstallSoftware(testPathResolver(t, dir), ".", &teamName, policy, packages, nil, nil)
		require.Len(t, errs, 1)
		var unknownErr *ParseUnknownKeyError
		require.ErrorAs(t, errs[0], &unknownErr)
		assert.Equal(t, "bad_field", unknownErr.Field)
	})

	// Point package_path at a file with one package not in a list, the Fleet 5 error should
	// name the file after the install_software.package_path key.
	t.Run("package_path file with one package not in a list fails with the Fleet 5 error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		sha := "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
		path := filepath.Join(dir, "pkg.yml")
		require.NoError(t, os.WriteFile(path, []byte("hash_sha256: "+sha+"\n"), 0o644))

		var installSoftware optjson.BoolOr[*PolicyInstallSoftware]
		installSoftware.Other = &PolicyInstallSoftware{PackagePath: path}

		policy := &Policy{Name: "bare policy", InstallSoftware: installSoftware}
		packages := []*fleet.SoftwarePackageSpec{{SHA256: sha}}
		errs := parsePolicyInstallSoftware(testPathResolver(t, dir), ".", &teamName, policy, packages, nil, nil)
		require.Len(t, errs, 1)
		expectedErr := fmt.Sprintf(`install_software.package_path: The single package format in %q is not available anymore. What to use instead: https://fleetdm.com/learn-more-about/fleet-5-upgrade`, path)
		assert.Equal(t, expectedErr, errs[0].Error())
	})

	// Point package_path at an empty file, parsing should fail with the not found error and an empty hash.
	t.Run("empty package_path file fails with the not found error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		path := filepath.Join(dir, "pkg.yml")
		require.NoError(t, os.WriteFile(path, []byte(""), 0o644))

		var installSoftware optjson.BoolOr[*PolicyInstallSoftware]
		installSoftware.Other = &PolicyInstallSoftware{PackagePath: path}

		policy := &Policy{Name: "empty policy", InstallSoftware: installSoftware}
		errs := parsePolicyInstallSoftware(testPathResolver(t, dir), ".", &teamName, policy, nil, nil, nil)
		require.Len(t, errs, 1)
		expectedErr := fmt.Sprintf(`failed to parse policy install_software "empty policy": install_software.package_path SHA256  not found on fleet: %s`, path)
		assert.Equal(t, expectedErr, errs[0].Error())
	})
	t.Run("fleet_maintained_app_slug valid", func(t *testing.T) {
		t.Parallel()

		var installSoftware optjson.BoolOr[*PolicyInstallSoftware]
		installSoftware.Other = &PolicyInstallSoftware{FleetMaintainedAppSlug: "zoom/darwin"}

		policy := &Policy{
			GitOpsPolicySpec: GitOpsPolicySpec{
				PolicySpec:      fleet.PolicySpec{Name: "fma policy"},
				InstallSoftware: installSoftware,
			},
		}
		fmasBySlug := map[string]*fleet.MaintainedAppSpec{"zoom/darwin": {Slug: "zoom/darwin"}}
		errs := parsePolicyInstallSoftware(testPathResolver(t, "."), ".", &teamName, policy, nil, nil, fmasBySlug)
		require.Nil(t, errs)
		assert.Equal(t, "zoom/darwin", policy.InstallSoftware.Other.FleetMaintainedAppSlug)
	})

	t.Run("fleet_maintained_app_slug not in FMAs", func(t *testing.T) {
		t.Parallel()

		var installSoftware optjson.BoolOr[*PolicyInstallSoftware]
		installSoftware.Other = &PolicyInstallSoftware{FleetMaintainedAppSlug: "notreal/darwin"}

		policy := &Policy{
			GitOpsPolicySpec: GitOpsPolicySpec{
				PolicySpec:      fleet.PolicySpec{Name: "bad fma policy"},
				InstallSoftware: installSoftware,
			},
		}
		fmasBySlug := map[string]*fleet.MaintainedAppSpec{"zoom/darwin": {Slug: "zoom/darwin"}}
		errs := parsePolicyInstallSoftware(testPathResolver(t, "."), ".", &teamName, policy, nil, nil, fmasBySlug)
		require.Len(t, errs, 1)
		assert.Contains(t, errs[0].Error(), `fleet_maintained_app_slug "notreal/darwin" not found`)
	})

	t.Run("fleet_maintained_app_slug with other fields errors", func(t *testing.T) {
		t.Parallel()

		var installSoftware optjson.BoolOr[*PolicyInstallSoftware]
		installSoftware.Other = &PolicyInstallSoftware{
			FleetMaintainedAppSlug: "zoom/darwin",
			HashSHA256:             "abc123",
		}

		policy := &Policy{
			GitOpsPolicySpec: GitOpsPolicySpec{
				PolicySpec:      fleet.PolicySpec{Name: "conflicting policy"},
				InstallSoftware: installSoftware,
			},
		}
		errs := parsePolicyInstallSoftware(testPathResolver(t, "."), ".", &teamName, policy, nil, nil, nil)
		require.Len(t, errs, 1)
		assert.Contains(t, errs[0].Error(), "install_software must have only one of package_path, app_store_id, hash_sha256, or fleet_maintained_app_slug")
	})

	t.Run("fleet_maintained_app_slug on global policy errors", func(t *testing.T) {
		t.Parallel()

		var installSoftware optjson.BoolOr[*PolicyInstallSoftware]
		installSoftware.Other = &PolicyInstallSoftware{FleetMaintainedAppSlug: "zoom/darwin"}

		policy := &Policy{
			GitOpsPolicySpec: GitOpsPolicySpec{
				PolicySpec:      fleet.PolicySpec{Name: "global fma policy"},
				InstallSoftware: installSoftware,
			},
		}
		errs := parsePolicyInstallSoftware(testPathResolver(t, "."), ".", nil, policy, nil, nil, nil)
		require.Len(t, errs, 1)
		assert.Contains(t, errs[0].Error(), "install_software can only be set on fleet-level policies")
	})

	t.Run("patch policy with the same fleet_maintained_app_slug", func(t *testing.T) {
		t.Parallel()

		var installSoftware optjson.BoolOr[*PolicyInstallSoftware]
		installSoftware.Other = &PolicyInstallSoftware{FleetMaintainedAppSlug: "zoom/darwin"}

		policy := &Policy{
			GitOpsPolicySpec: GitOpsPolicySpec{
				PolicySpec: fleet.PolicySpec{
					Name:                   "fma policy",
					Type:                   fleet.PolicyTypePatch,
					FleetMaintainedAppSlug: "zoom/darwin",
				},
				InstallSoftware: installSoftware,
			},
		}
		fmasBySlug := map[string]*fleet.MaintainedAppSpec{"zoom/darwin": {Slug: "zoom/darwin"}}
		errs := parsePolicyInstallSoftware(testPathResolver(t, "."), ".", &teamName, policy, nil, nil, fmasBySlug)
		require.Nil(t, errs)
		assert.Equal(t, "zoom/darwin", policy.FleetMaintainedAppSlug)
		assert.Equal(t, "zoom/darwin", policy.InstallSoftware.Other.FleetMaintainedAppSlug)
	})

	t.Run("patch policy with different fleet_maintained_app_slug", func(t *testing.T) {
		t.Parallel()

		var installSoftware optjson.BoolOr[*PolicyInstallSoftware]
		installSoftware.Other = &PolicyInstallSoftware{FleetMaintainedAppSlug: "zoom/darwin"}

		policy := &Policy{
			GitOpsPolicySpec: GitOpsPolicySpec{
				PolicySpec: fleet.PolicySpec{
					Name:                   "fma policy",
					Type:                   fleet.PolicyTypePatch,
					FleetMaintainedAppSlug: "1password/darwin",
				},
				InstallSoftware: installSoftware,
			},
		}
		fmasBySlug := map[string]*fleet.MaintainedAppSpec{"zoom/darwin": {Slug: "zoom/darwin"}, "1password/darwin": {Slug: "1password/darwin"}}
		errs := parsePolicyInstallSoftware(testPathResolver(t, "."), ".", &teamName, policy, nil, nil, fmasBySlug)
		require.Nil(t, errs)
		assert.Equal(t, "1password/darwin", policy.FleetMaintainedAppSlug)
		assert.Equal(t, "zoom/darwin", policy.InstallSoftware.Other.FleetMaintainedAppSlug)
	})

	// Helpers for the multi-package sub-selector tests.
	// Hashes intentionally include hex letters — an all-digit value would parse
	// as a YAML number and never reach the SHA-string field.
	sha1 := "aaaa111111111111111111111111111111111111111111111111111111111111"
	sha2 := "bbbb222222222222222222222222222222222222222222222222222222222222"
	url1 := "https://example.com/pkg-a.pkg"
	url2 := "https://example.com/pkg-b.pkg"
	writeMultiPackageFile := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		content := fmt.Sprintf(
			"- url: %s\n  hash_sha256: %s\n- url: %s\n  hash_sha256: %s\n",
			url1, sha1, url2, sha2,
		)
		path := filepath.Join(dir, "multi.yml")
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
		return path
	}
	t.Run("bare hash_sha256 resolves against the team's packages", func(t *testing.T) {
		t.Parallel()

		var installSoftware optjson.BoolOr[*PolicyInstallSoftware]
		installSoftware.Other = &PolicyInstallSoftware{HashSHA256: sha2}

		policy := &Policy{
			GitOpsPolicySpec: GitOpsPolicySpec{
				PolicySpec:      fleet.PolicySpec{Name: "multi hash policy"},
				InstallSoftware: installSoftware,
			},
		}
		packages := []*fleet.SoftwarePackageSpec{
			{URL: url1, SHA256: sha1},
			{URL: url2, SHA256: sha2},
		}
		errs := parsePolicyInstallSoftware(testPathResolver(t, "."), ".", &teamName, policy, packages, nil, nil)
		require.Nil(t, errs)
		assert.Equal(t, url2, policy.InstallSoftwareURL)
		assert.Equal(t, sha2, policy.InstallSoftware.Other.HashSHA256)
	})

	t.Run("bare hash_sha256 not found on fleet errors", func(t *testing.T) {
		t.Parallel()

		bogusSHA := "cccc999999999999999999999999999999999999999999999999999999999999"

		var installSoftware optjson.BoolOr[*PolicyInstallSoftware]
		installSoftware.Other = &PolicyInstallSoftware{HashSHA256: bogusSHA}

		policy := &Policy{
			GitOpsPolicySpec: GitOpsPolicySpec{
				PolicySpec:      fleet.PolicySpec{Name: "stale hash policy"},
				InstallSoftware: installSoftware,
			},
		}
		packages := []*fleet.SoftwarePackageSpec{{URL: url1, SHA256: sha1}}
		errs := parsePolicyInstallSoftware(testPathResolver(t, "."), ".", &teamName, policy, packages, nil, nil)
		require.Len(t, errs, 1)
		assert.Contains(t, errs[0].Error(), fmt.Sprintf("install_software.hash_sha256 %s not found on fleet", bogusSHA))
	})

	t.Run("software not found on fleet errors say fleet", func(t *testing.T) {
		t.Parallel()

		bogusSHA := "dddd999999999999999999999999999999999999999999999999999999999999"
		dir := t.TempDir()
		shaOnlyPath := filepath.Join(dir, "sha.yml")
		require.NoError(t, os.WriteFile(shaOnlyPath, []byte("- hash_sha256: "+bogusSHA+"\n"), 0o644))

		cases := []struct {
			name     string
			software *PolicyInstallSoftware
			wantErr  string
		}{
			{"package_path SHA256", &PolicyInstallSoftware{PackagePath: shaOnlyPath}, fmt.Sprintf("install_software.package_path SHA256 %s not found on fleet: %s", bogusSHA, shaOnlyPath)},
			{"app_store_id", &PolicyInstallSoftware{AppStoreID: "123"}, fmt.Sprintf("install_software.app_store_id 123 not found on fleet %s", teamName)},
			{"fleet_maintained_app_slug", &PolicyInstallSoftware{FleetMaintainedAppSlug: "1password/darwin"}, fmt.Sprintf(`install_software.fleet_maintained_app_slug "1password/darwin" not found in software.fleet_maintained_apps for fleet %s`, teamName)},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var installSoftware optjson.BoolOr[*PolicyInstallSoftware]
				installSoftware.Other = tc.software
				policy := &Policy{Name: "missing software policy", InstallSoftware: installSoftware}
				errs := parsePolicyInstallSoftware(testPathResolver(t, dir), ".", &teamName, policy, nil, nil, nil)
				require.Len(t, errs, 1)
				assert.Contains(t, errs[0].Error(), tc.wantErr)
			})
		}
	})

	t.Run("package_path pointing at a multi-package file errors with hash_sha256 hint", func(t *testing.T) {
		t.Parallel()

		path := writeMultiPackageFile(t)

		var installSoftware optjson.BoolOr[*PolicyInstallSoftware]
		installSoftware.Other = &PolicyInstallSoftware{PackagePath: path}

		policy := &Policy{
			GitOpsPolicySpec: GitOpsPolicySpec{
				PolicySpec:      fleet.PolicySpec{Name: "multi package_path policy"},
				InstallSoftware: installSoftware,
			},
		}
		errs := parsePolicyInstallSoftware(testPathResolver(t, filepath.Dir(path)), ".", &teamName, policy, nil, nil, nil)
		require.Len(t, errs, 1)
		assert.Contains(t, errs[0].Error(), "contains multiple packages; use install_software.hash_sha256 to select one, or split the packages into single-package YAML files")
	})

	t.Run("package_path combined with hash_sha256 errors", func(t *testing.T) {
		t.Parallel()

		var installSoftware optjson.BoolOr[*PolicyInstallSoftware]
		installSoftware.Other = &PolicyInstallSoftware{
			PackagePath: "./whatever.yml",
			HashSHA256:  sha1,
		}

		policy := &Policy{
			GitOpsPolicySpec: GitOpsPolicySpec{
				PolicySpec:      fleet.PolicySpec{Name: "combo policy"},
				InstallSoftware: installSoftware,
			},
		}
		errs := parsePolicyInstallSoftware(testPathResolver(t, "."), ".", &teamName, policy, nil, nil, nil)
		require.Len(t, errs, 1)
		assert.Contains(t, errs[0].Error(), "install_software.package_path and install_software.hash_sha256 are alternatives. Use hash_sha256 alone to pin a package by hash, or split the multi-package YAML into single-package YAML files and use package_path.")
	})
}

func TestGitOpsPresenceTracking(t *testing.T) {
	t.Run("labels present", func(t *testing.T) {
		gitops, err := gitOpsFromString(t, `
org_settings:
  server_settings:
    server_url: https://example.com
  org_info:
    org_name: Test
labels:
  - name: test-label
    query: SELECT 1
`)
		require.NoError(t, err)
		assert.True(t, gitops.LabelsPresent)
	})

	t.Run("labels absent", func(t *testing.T) {
		gitops, err := gitOpsFromString(t, `
org_settings:
  server_settings:
    server_url: https://example.com
  org_info:
    org_name: Test
`)
		require.NoError(t, err)
		assert.False(t, gitops.LabelsPresent)
		assert.Nil(t, gitops.Labels, "absent labels should be nil")
	})

	t.Run("labels present but empty", func(t *testing.T) {
		gitops, err := gitOpsFromString(t, `
org_settings:
  server_settings:
    server_url: https://example.com
  org_info:
    org_name: Test
labels:
`)
		require.NoError(t, err)
		assert.True(t, gitops.LabelsPresent)
		assert.Nil(t, gitops.Labels, "empty labels section should result in nil")
	})

	t.Run("secrets present", func(t *testing.T) {
		gitops, err := gitOpsFromString(t, `
org_settings:
  server_settings:
    server_url: https://example.com
  org_info:
    org_name: Test
  secrets:
    - secret: mysecret
`)
		require.NoError(t, err)
		assert.True(t, gitops.SecretsPresent)
	})

	t.Run("secrets absent", func(t *testing.T) {
		gitops, err := gitOpsFromString(t, `
org_settings:
  server_settings:
    server_url: https://example.com
  org_info:
    org_name: Test
`)
		require.NoError(t, err)
		assert.False(t, gitops.SecretsPresent)
	})

	t.Run("software present on team", func(t *testing.T) {
		premiumConfig := &fleet.EnrichedAppConfig{}
		premiumConfig.License = &fleet.LicenseInfo{Tier: fleet.TierPremium}

		path, basePath := createTempFile(t, "", `
name: TestTeam
software:
  packages:
    - url: https://example.com/pkg.deb
`)
		gitops, err := parseGitOpsFile(path, basePath, premiumConfig, nopLogf)
		require.NoError(t, err)
		assert.True(t, gitops.SoftwarePresent)
	})

	t.Run("software absent on team", func(t *testing.T) {
		premiumConfig := &fleet.EnrichedAppConfig{}
		premiumConfig.License = &fleet.LicenseInfo{Tier: fleet.TierPremium}

		path, basePath := createTempFile(t, "", `
name: TestTeam
`)
		gitops, err := parseGitOpsFile(path, basePath, premiumConfig, nopLogf)
		require.NoError(t, err)
		assert.False(t, gitops.SoftwarePresent)
	})

	t.Run("custom host vitals present", func(t *testing.T) {
		gitops, err := gitOpsFromString(t, `
org_settings:
  server_settings:
    server_url: https://example.com
  org_info:
    org_name: Test
custom_host_vitals:
  - name: Asset tag
  - name: Department
`)
		require.NoError(t, err)
		assert.True(t, gitops.CustomHostVitalsPresent)
		assert.ElementsMatch(t, []fleet.CustomHostVital{{Name: "Asset tag"}, {Name: "Department"}}, gitops.CustomHostVitals)
	})

	t.Run("custom host vitals absent", func(t *testing.T) {
		gitops, err := gitOpsFromString(t, `
org_settings:
  server_settings:
    server_url: https://example.com
  org_info:
    org_name: Test
`)
		require.NoError(t, err)
		assert.False(t, gitops.CustomHostVitalsPresent)
		assert.Nil(t, gitops.CustomHostVitals, "absent custom_host_vitals should be nil")
	})

	t.Run("custom host vitals present but empty", func(t *testing.T) {
		gitops, err := gitOpsFromString(t, `
org_settings:
  server_settings:
    server_url: https://example.com
  org_info:
    org_name: Test
custom_host_vitals:
`)
		require.NoError(t, err)
		assert.True(t, gitops.CustomHostVitalsPresent)
		assert.Empty(t, gitops.CustomHostVitals)
	})
}

func TestGitOpsCustomHostVitals(t *testing.T) {
	t.Run("rejected on a team file", func(t *testing.T) {
		path, basePath := createTempFile(t, "", `
name: TestTeam
custom_host_vitals:
  - name: Asset tag
`)
		_, err := parseGitOpsFile(path, basePath, nil, nopLogf)
		require.ErrorContains(t, err, "'custom_host_vitals' cannot be set on a fleet file")
	})

	t.Run("rejects an invalid name", func(t *testing.T) {
		_, err := gitOpsFromString(t, `
org_settings:
  server_settings:
    server_url: https://example.com
  org_info:
    org_name: Test
custom_host_vitals:
  - name: " Asset tag"
`)
		require.ErrorContains(t, err, "custom host vital name cannot have leading or trailing whitespace")
	})

	t.Run("rejects an unknown key", func(t *testing.T) {
		_, err := gitOpsFromString(t, `
org_settings:
  server_settings:
    server_url: https://example.com
  org_info:
    org_name: Test
custom_host_vitals:
  - name: Asset tag
    id: 1
`)
		require.Error(t, err)
	})
}

func TestGitOpsFMACategoriesPresence(t *testing.T) {
	t.Parallel()

	parse := func(t *testing.T, categoriesYAML string) optjson.Slice[string] {
		config := getTeamConfig(nil)
		config += "software:\n  fleet_maintained_apps:\n    - slug: 1password/darwin\n" + categoriesYAML
		path, basePath := createTempFile(t, "", config)
		gitops, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
		require.NoError(t, err)
		require.Len(t, gitops.Software.FleetMaintainedApps, 1)
		return gitops.Software.FleetMaintainedApps[0].Categories
	}

	t.Run("omitted key is unset", func(t *testing.T) {
		t.Parallel()
		cats := parse(t, "")
		assert.False(t, cats.Set)
	})

	t.Run("categories: (null) is set but not valid", func(t *testing.T) {
		t.Parallel()
		cats := parse(t, "      categories:\n")
		assert.True(t, cats.Set)
		assert.False(t, cats.Valid)
		assert.Empty(t, cats.Value)
	})

	t.Run("categories: [] is set and valid", func(t *testing.T) {
		t.Parallel()
		cats := parse(t, "      categories: []\n")
		assert.True(t, cats.Set)
		assert.True(t, cats.Valid)
		assert.Empty(t, cats.Value)
	})

	t.Run("categories with a value is set with the value", func(t *testing.T) {
		t.Parallel()
		cats := parse(t, "      categories:\n        - somevalue\n")
		assert.True(t, cats.Set)
		assert.True(t, cats.Valid)
		assert.Equal(t, []string{"somevalue"}, cats.Value)
	})
}

func TestDuplicatePatchPolicySlug(t *testing.T) {
	t.Parallel()

	// Every slug referenced by a patch policy must be declared under software.fleet_maintained_apps.
	fmaSoftware := `
software:
  fleet_maintained_apps:
    - slug: google-chrome/darwin
    - slug: 1password/darwin
    - slug: firefox/darwin
`

	tests := []struct {
		name     string
		policies string
		// wantErrs empty means the config must apply cleanly.
		wantErrs []string
	}{
		{
			// Before this check the second patch policy silently overwrote the first.
			name: "two patch policies with the same slug",
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
  - name: Chrome up to date again
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
`,
			wantErrs: []string{`Couldn't add multiple policies with type "patch" for "fleet_maintained_app_slug": "google-chrome/darwin".`},
		},
		{
			// Each duplicated slug gets its own error, driven by the slug in the config.
			name: "two slugs each duplicated report one error per slug",
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
  - name: Chrome up to date again
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
  - name: 1Password up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: 1password/darwin
  - name: 1Password up to date again
    type: patch
    platform: darwin
    fleet_maintained_app_slug: 1password/darwin
`,
			wantErrs: []string{
				`Couldn't add multiple policies with type "patch" for "fleet_maintained_app_slug": "google-chrome/darwin".`,
				`Couldn't add multiple policies with type "patch" for "fleet_maintained_app_slug": "1password/darwin".`,
			},
		},
		{
			// MySQL matches the slugs case-insensitively, so both policies are for the same app.
			name: "slugs that differ only in case are duplicates",
			policies: `
policies:
  - name: Chrome A
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
  - name: Chrome B
    type: patch
    platform: darwin
    fleet_maintained_app_slug: Google-Chrome/darwin
`,
			wantErrs: []string{
				`Couldn't add multiple policies with type "patch" for "fleet_maintained_app_slug": "google-chrome/darwin".`,
			},
		},
		{
			// A slug used by three patch policies is still reported a single time.
			name: "slug used three times is reported once",
			policies: `
policies:
  - name: Chrome A
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
  - name: Chrome B
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
  - name: Chrome C
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
`,
			wantErrs: []string{`Couldn't add multiple policies with type "patch" for "fleet_maintained_app_slug": "google-chrome/darwin".`},
		},
		{
			// Duplicate names and duplicate patch slug surface together.
			name: "duplicate names and duplicate patch slug both reported",
			policies: `
policies:
  - name: Same name
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
  - name: Same name
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
`,
			wantErrs: []string{
				"duplicate policy names",
				`Couldn't add multiple policies with type "patch" for "fleet_maintained_app_slug": "google-chrome/darwin".`,
			},
		},
		{
			// A dynamic install_software policy and a patch policy may share a slug.
			name: "dynamic install_software and patch with the same slug is allowed",
			policies: `
policies:
  - name: Chrome installed
    platform: darwin
    query: SELECT 1 FROM apps WHERE bundle_identifier = 'com.google.Chrome';
    install_software:
      fleet_maintained_app_slug: google-chrome/darwin
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
`,
		},
		{
			name: "two patch policies with different slugs is allowed",
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
  - name: Firefox up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: firefox/darwin
`,
		},
		{
			name: "dynamic policy with base fleet_maintained_app_slug is rejected",
			policies: `
policies:
  - name: Install Google Chrome
    type: dynamic
    platform: darwin
    query: "SELECT 1;"
    fleet_maintained_app_slug: google-chrome/darwin
    install_software: true
`,
			wantErrs: []string{`"fleet_maintained_app_slug" is only supported for patch policies`},
		},
		{
			name: "dynamic policy with install_software true and no slug is allowed (does nothing)",
			policies: `
policies:
  - name: Some dynamic policy
    type: dynamic
    platform: darwin
    query: "SELECT 1;"
    install_software: true
`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			config := getTeamConfig([]string{"policies"}) + fmaSoftware + tc.policies
			path, basePath := createTempFile(t, "", config)
			_, err := parseGitOpsFile(path, basePath, premiumAppConfig(), nopLogf)
			if len(tc.wantErrs) == 0 {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			for _, want := range tc.wantErrs {
				assert.ErrorContains(t, err, want)
			}
		})
	}
}

func TestGitOpsPatchPolicyOptions(t *testing.T) {
	t.Parallel()

	const fmaSoftware = `
software:
  fleet_maintained_apps:
    - slug: google-chrome/darwin
`
	// An FMA that carries a user-authored pre_install_query, which patch-when-closed rejects.
	const fmaSoftwareWithPreInstall = `
software:
  fleet_maintained_apps:
    - slug: google-chrome/darwin
      pre_install_query:
        path: ./preinstall.yml
`
	const fmaSoftwareWindows = `
software:
  fleet_maintained_apps:
    - slug: google-chrome/windows
`

	tests := []struct {
		name     string
		software string
		policies string
		// wantErrs empty means the config must apply cleanly.
		wantErrs []string
		// unwantedErrs are messages the config must not produce alongside wantErrs.
		unwantedErrs []string
		// wantCA, when set, asserts the resulting ContinuousAutomationsEnabled on the single policy.
		wantCA *bool
		// wantDeadline, when set, asserts the resulting PatchDeadline on the single policy.
		wantDeadline *bool
		// wantForcePatch, when set, asserts the resulting ForcePatch on the single policy.
		wantForcePatch *bool
		// wantLog, when set, is a message the parser must log.
		wantLog string
	}{
		{
			name:     "patch_when_closed with continuous_automations omitted auto-sets it true",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    patch_when_closed: true
`,
			wantCA: new(true),
		},
		{
			name:     "patch_when_closed with continuous_automations explicitly true applies",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    continuous_automations_enabled: true
    patch_when_closed: true
`,
			wantCA: new(true),
		},
		{
			name:     "patch_when_closed with explicit continuous_automations false is rejected",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    continuous_automations_enabled: false
    patch_when_closed: true
`,
			wantErrs: []string{`If "patch_when_closed" is true, "continuous_automations_enabled" can't be set to false.`},
		},
		{
			name:     "patch_when_closed rejects a pre_install_query on the referenced FMA",
			software: fmaSoftwareWithPreInstall,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    patch_when_closed: true
`,
			wantErrs: []string{`"pre_install_query" can't be set on Fleet-maintained app "google-chrome/darwin"`},
		},
		{
			// Backward compat: without the key, continuous automations stay off.
			name:     "patch policy without patch_when_closed leaves continuous_automations off",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
`,
			wantCA:       new(false),
			wantDeadline: new(false),
		},
		{
			name:     "notify_before_patching with continuous_automations omitted auto-sets it true",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    notify_before_patching: true
`,
			wantCA: new(true),
		},
		{
			name:     "notify_before_patching with explicit continuous_automations false is rejected",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    continuous_automations_enabled: false
    notify_before_patching: true
`,
			wantErrs: []string{`If "notify_before_patching" is true, "continuous_automations_enabled" can't be set to false.`},
		},
		{
			name:     "notify_before_patching rejects a pre_install_query on the referenced FMA",
			software: fmaSoftwareWithPreInstall,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    notify_before_patching: true
`,
			wantErrs: []string{`"pre_install_query" can't be set on Fleet-maintained app "google-chrome/darwin" when "notify_before_patching" is true`},
		},
		{
			// PolicySpec.Verify runs during parsing, so a dry run rejects this too.
			name:     "notify_before_patching on a dynamic policy is rejected",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome installed
    type: dynamic
    query: SELECT 1;
    platform: darwin
    notify_before_patching: true
`,
			wantErrs: []string{`"notify_before_patching" is only supported for patch policies`},
		},
		{
			// Caught during parsing so a dry run rejects it, not just a real apply.
			name:     "notify_before_patching together with patch_when_closed is rejected",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    patch_when_closed: true
    notify_before_patching: true
`,
			wantErrs: []string{`Only one of "force_patch", "patch_when_closed", "notify_before_patching", or "patch_deadline" can be set to true.`},
		},
		{
			// The dry run skips the policy apply, so without this check only a real apply rejects it.
			name:     "notify_before_patching on a Windows Fleet-maintained app is rejected",
			software: fmaSoftwareWindows,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    fleet_maintained_app_slug: google-chrome/windows
    notify_before_patching: true
`,
			wantErrs: []string{`"notify_before_patching" is only available for macOS Fleet-maintained apps.`},
		},
		{
			// The slug names no Fleet-maintained app, so there is no platform to judge and the missing app is the only problem worth reporting.
			name:     "notify_before_patching on a slug missing from software reports only the missing Fleet-maintained app",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    fleet_maintained_app_slug: google-chrome/windows
    notify_before_patching: true
`,
			wantErrs:     []string{`isn't specified under "software.fleet_maintained_apps."`},
			unwantedErrs: []string{"only available for macOS Fleet-maintained apps"},
		},
		{
			name:     "patch_when_closed on a Windows Fleet-maintained app still applies",
			software: fmaSoftwareWindows,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    fleet_maintained_app_slug: google-chrome/windows
    patch_when_closed: true
`,
			wantCA: new(true),
		},
		{
			name:     "patch_deadline with continuous_automations omitted auto-sets it true",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    patch_deadline: true
`,
			wantCA:       new(true),
			wantDeadline: new(true),
		},
		{
			name:     "patch_deadline with explicit continuous_automations false is rejected",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    continuous_automations_enabled: false
    patch_deadline: true
`,
			wantErrs: []string{`If "patch_deadline" is true, "continuous_automations_enabled" can't be set to false.`},
		},
		{
			name:     "patch_deadline rejects a pre_install_query on the referenced FMA",
			software: fmaSoftwareWithPreInstall,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    patch_deadline: true
`,
			wantErrs: []string{`"pre_install_query" can't be set on Fleet-maintained app "google-chrome/darwin" when "patch_deadline" is true`},
		},
		{
			name:     "patch_deadline on a dynamic policy is rejected",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome installed
    type: dynamic
    query: SELECT 1;
    platform: darwin
    patch_deadline: true
`,
			wantErrs: []string{`"patch_deadline" is only supported for patch policies`},
		},
		{
			name:     "patch_deadline together with patch_when_closed is rejected",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    patch_when_closed: true
    patch_deadline: true
`,
			wantErrs: []string{`Only one of "force_patch", "patch_when_closed", "notify_before_patching", or "patch_deadline" can be set to true.`},
		},
		{
			name:     "patch_deadline together with notify_before_patching is rejected",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    notify_before_patching: true
    patch_deadline: true
`,
			wantErrs: []string{`Only one of "force_patch", "patch_when_closed", "notify_before_patching", or "patch_deadline" can be set to true.`},
		},
		{
			name:     "patch_deadline on a Windows Fleet-maintained app is rejected",
			software: fmaSoftwareWindows,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    fleet_maintained_app_slug: google-chrome/windows
    patch_deadline: true
`,
			wantErrs:     []string{`"patch_deadline" is available for macOS Fleet-maintained apps. It's coming soon to Windows.`},
			unwantedErrs: []string{"notify_before_patching"},
		},
		{
			name:     "patch_deadline false applies and leaves continuous_automations off",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    patch_deadline: false
`,
			wantCA:       new(false),
			wantDeadline: new(false),
		},
		{
			name:     "force_patch on a patch policy applies and leaves continuous_automations off",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    force_patch: true
`,
			wantCA:         new(false),
			wantForcePatch: new(true),
		},
		{
			name:     "install_software true alone on a patch policy force patches and logs the deprecation warning",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    install_software: true
`,
			wantCA:         new(false),
			wantForcePatch: new(true),
			wantLog:        `[!] The "policies.install_software" key is deprecated. Use "policies.force_patch" instead.`,
		},
		{
			name:     "install_software object alone on a patch policy force patches and logs the deprecation warning",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    install_software:
      fleet_maintained_app_slug: google-chrome/darwin
`,
			wantForcePatch: new(true),
			wantLog:        `[!] The "policies.install_software" key is deprecated. Use "policies.force_patch" instead.`,
		},
		{
			name:     "install_software true with patch_when_closed patches when closed and the warning names patch_when_closed",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    install_software: true
    patch_when_closed: true
`,
			wantCA:         new(true),
			wantForcePatch: new(false),
			wantLog:        `[!] The "policies.install_software" key is deprecated. Use "policies.patch_when_closed" instead.`,
		},
		{
			name:     "install_software true together with force_patch is rejected and logs the deprecation warning",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    install_software: true
    force_patch: true
`,
			wantErrs: []string{`Couldn't apply policy "Chrome up to date": If "force_patch" is set, "install_software" can't be set.`},
			wantLog:  `[!] The "policies.install_software" key is deprecated. Use "policies.force_patch" instead.`,
		},
		{
			name:     "install_software true with force_patch false is rejected",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    install_software: true
    force_patch: false
`,
			wantErrs: []string{`Couldn't apply policy "Chrome up to date": If "force_patch" is set, "install_software" can't be set.`},
		},
		{
			name:     "install_software true with force_patch false and patch_when_closed is rejected",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    install_software: true
    force_patch: false
    patch_when_closed: true
`,
			wantErrs: []string{`Couldn't apply policy "Chrome up to date": If "force_patch" is set, "install_software" can't be set.`},
		},
		{
			name:     "install_software false together with notify_before_patching is rejected",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    install_software: false
    notify_before_patching: true
`,
			wantErrs:     []string{`Couldn't apply policy "Chrome up to date": If "notify_before_patching" is true, "install_software" can't be set to false.`},
			unwantedErrs: []string{"fleet-5-upgrade"},
		},
		{
			name:     "install_software false with force_patch false is allowed",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    install_software: false
    force_patch: false
`,
			wantCA:         new(false),
			wantForcePatch: new(false),
		},
		{
			name:     "install_software false alone on a patch policy applies as report only and logs the deprecation warning",
			software: fmaSoftware,
			policies: `
policies:
  - name: Chrome up to date
    type: patch
    platform: darwin
    fleet_maintained_app_slug: google-chrome/darwin
    install_software: false
`,
			wantCA:         new(false),
			wantForcePatch: new(false),
			wantLog:        "[!] The \"policies.install_software\" key is deprecated.\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			config := getTeamConfig([]string{"policies"}) + tc.software + tc.policies
			path, basePath := createTempFile(t, "", config)
			var logs strings.Builder
			logFn := func(format string, a ...any) {
				logs.WriteString(fmt.Sprintf(format, a...))
			}
			g, err := parseGitOpsFile(path, basePath, premiumAppConfig(), logFn)
			if tc.wantLog != "" {
				assert.Contains(t, logs.String(), tc.wantLog)
			}
			if len(tc.wantErrs) > 0 {
				for _, want := range tc.wantErrs {
					require.ErrorContains(t, err, want)
				}
				for _, unwanted := range tc.unwantedErrs {
					require.NotContains(t, err.Error(), unwanted)
				}
				return
			}
			require.NoError(t, err)
			require.Len(t, g.Policies, 1)
			if tc.wantCA != nil {
				assert.Equal(t, *tc.wantCA, g.Policies[0].ContinuousAutomationsEnabled)
			}
			if tc.wantDeadline != nil {
				assert.Equal(t, *tc.wantDeadline, g.Policies[0].PatchDeadline)
			}
			if tc.wantForcePatch != nil {
				assert.Equal(t, *tc.wantForcePatch, g.Policies[0].ForcePatch)
			}
		})
	}
}

func TestValidateTeamWebhookSettingsHostActivitiesWebhook(t *testing.T) {
	t.Parallel()

	settings := func(haw any) map[string]any {
		return map[string]any{"webhook_settings": map[string]any{"host_activities_webhook": haw}}
	}

	cases := []struct {
		name    string
		haw     any
		wantErr string
	}{
		{"valid", map[string]any{"enable_host_activities_webhook": true, "destination_url": "https://example.com/hook"}, ""},
		{"null is allowed", nil, ""},
		{"non-object", "bad", "'settings.webhook_settings.host_activities_webhook' must be an object or null"},
		{"misspelled key", map[string]any{"enable_host_activity_webhook": true}, "unsupported option 'enable_host_activity_webhook' in settings.webhook_settings.host_activities_webhook"},
		{"string enable flag", map[string]any{"enable_host_activities_webhook": "true"}, "'settings.webhook_settings.host_activities_webhook.enable_host_activities_webhook' must be a boolean"},
		{"non-string destination_url", map[string]any{"destination_url": 123}, "'settings.webhook_settings.host_activities_webhook.destination_url' must be a string"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := validateTeamWebhookSettings(settings(c.haw), nil).ErrorOrNil()
			if c.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, c.wantErr)
			}
		})
	}
}

func TestGitOpsProfileActivation(t *testing.T) {
	writeConfig := func(t *testing.T, profileEntry string) (string, string) {
		dir := t.TempDir()
		libDir := filepath.Join(dir, "lib")
		require.NoError(t, os.Mkdir(libDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(libDir, "ddm.json"),
			[]byte(`{"Type":"com.apple.configuration.passcode.settings","Identifier":"com.fleet.cfg","Payload":{"Echo":"x"}}`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(libDir, "ddm2.json"),
			[]byte(`{"Type":"com.apple.configuration.passcode.settings","Identifier":"com.fleet.cfg2","Payload":{"Echo":"x"}}`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(libDir, "activation.json"),
			[]byte(`{"Type":"com.apple.activation.simple","Identifier":"com.fleet.act","Payload":{"StandardConfigurations":["com.fleet.cfg"]}}`), 0o644))

		config := `
reports:
policies:
agent_options:
org_settings:
  server_settings:
  org_info:
  secrets:
controls:
  apple_settings:
    configuration_profiles:
` + profileEntry
		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))
		return dir, yamlPath
	}

	t.Run("activation path is resolved to an absolute path", func(t *testing.T) {
		dir, yamlPath := writeConfig(t, "      - path: ./lib/ddm.json\n        activation: ./lib/activation.json\n")

		gitops, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
		require.NoError(t, err)

		macOSSettings, ok := gitops.Controls.MacOSSettings.(fleet.GitOpsMacOSSettings)
		require.True(t, ok, "unexpected type %T", gitops.Controls.MacOSSettings)
		require.Len(t, macOSSettings.CustomSettings, 1)

		// The resolved path must be absolute so gitops works from any directory.
		got := macOSSettings.CustomSettings[0].Activation
		require.True(t, filepath.IsAbs(got), "activation path should be absolute, got %q", got)
		require.Equal(t, filepath.Join(dir, "lib", "activation.json"), got)
	})

	t.Run("activation with a glob is rejected", func(t *testing.T) {
		dir, yamlPath := writeConfig(t, "      - paths: ./lib/*.json\n        activation: ./lib/activation.json\n")

		_, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
		require.Error(t, err)
		require.Contains(t, err.Error(), `cannot use "activation" with "paths"`)
	})

	t.Run("missing activation file errors", func(t *testing.T) {
		dir, yamlPath := writeConfig(t, "      - path: ./lib/ddm.json\n        activation: ./lib/nope.json\n")

		_, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to read activation file")
	})
}

func TestGitOpsPolicyWithResendConfigurationProfile(t *testing.T) {
	//nolint:gosec // G101: test fixture, not a real credential.
	const passwordProfile = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadDisplayName</key>
	<string>Password policy</string>
	<key>PayloadIdentifier</key>
	<string>com.fleet.password</string>
	<key>PayloadScope</key>
	<string>System</string>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>F7CF282E-D91B-44E9-922F-A719634F9C8E</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
</dict>
</plist>
`

	// certProfile substitutes base64 data through an env var and a Fleet secret,
	// neither of which is expanded on disk.
	const certProfile = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadDisplayName</key>
	<string>Cert profile</string>
	<key>PayloadIdentifier</key>
	<string>com.fleet.cert</string>
	<key>PayloadScope</key>
	<string>System</string>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>F7CF282E-D91B-44E9-922F-A719634F9C8F</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
	<key>PayloadContent</key>
	<array>
		<dict>
			<key>PayloadType</key>
			<string>com.apple.security.pkcs12</string>
			<key>PayloadContent</key>
			<data>$CERT_B64</data>
			<key>Password</key>
			<string>$FLEET_SECRET_CERT_PASSWORD</string>
		</dict>
	</array>
</dict>
</plist>
`

	// writeConfig lays out a gitops dir holding one macOS and one Windows profile,
	// then appends the given policies section to a team (or global) config.
	writeConfig := func(t *testing.T, global bool, policies string) (*GitOps, error) {
		// t.Setenv restores the previous value on cleanup, but it rules out t.Parallel.
		for k, v := range map[string]string{"CERT_B64": "aGVsbG8gd29ybGQ=", "FLEET_SECRET_CERT_PASSWORD": "p4ssw0rd"} {
			t.Setenv(k, v)
		}
		dir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(dir, "lib"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "lib", "password.MOBILECoNFIG"), []byte(passwordProfile), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "lib", "screenlock.XmL"), []byte("<Replace></Replace>"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "lib", "cert.mobileconfig"), []byte(certProfile), 0o644))

		exclude := []string{"controls", "policies"}
		config := getTeamConfig(exclude)
		if global {
			config = getGlobalConfig(exclude)
		}
		config += `
controls:
  apple_settings:
    configuration_profiles:
      - path: ./lib/password.MOBILECoNFIG
      - path: ./lib/cert.mobileconfig
  windows_settings:
    configuration_profiles:
      - path: ./lib/screenlock.XmL
` + policies

		yamlPath := filepath.Join(dir, "gitops.yml")
		require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))
		return parseGitOpsFile(yamlPath, dir, nil, nopLogf)
	}

	t.Run("resolves macOS and Windows profile names defined in controls", func(t *testing.T) {
		got, err := writeConfig(t, false, `
policies:
- name: Mac policy
  query: SELECT 1;
  resend_configuration_profile: Password policy
- name: Windows policy
  query: SELECT 1;
  resend_configuration_profile: screenlock
- name: No resend policy
  query: SELECT 1;
`)
		require.NoError(t, err)
		require.Len(t, got.Policies, 3)
		require.Equal(t, "Password policy", got.Policies[0].ResendConfigurationProfile)
		require.Equal(t, "screenlock", got.Policies[1].ResendConfigurationProfile)
		// Policies without the key get an empty name so the server unsets any existing profile.
		require.Empty(t, got.Policies[2].ResendConfigurationProfile)
	})

	t.Run("resolves a profile with variables substituted into a data payload", func(t *testing.T) {
		got, err := writeConfig(t, false, `
policies:
- name: Mac policy
  query: SELECT 1;
  resend_configuration_profile: Cert profile
`)
		require.NoError(t, err)
		require.Len(t, got.Policies, 1)
		require.Equal(t, "Cert profile", got.Policies[0].ResendConfigurationProfile)
	})

	t.Run("errors when the profile is not defined in controls", func(t *testing.T) {
		_, err := writeConfig(t, false, `
policies:
- name: Mac policy
  query: SELECT 1;
  resend_configuration_profile: Not a profile
`)
		require.ErrorContains(t, err, `configuration profile "Not a profile" was not defined in controls`)
	})

	t.Run("errors on global policies", func(t *testing.T) {
		_, err := writeConfig(t, true, `
policies:
- name: Mac policy
  query: SELECT 1;
  resend_configuration_profile: Password policy
`)
		require.ErrorContains(t, err, "resend_configuration_profile can only be set on fleet-level policies")
	})
}

const emptyMCProfile = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadDisplayName</key>
	<string>Empty Profile</string>
	<key>PayloadIdentifier</key>
	<string>empty-profile-identifier</string>
	<key>PayloadType</key>
	<string>Configuration</string>
</dict>
</plist>`

func TestAppStoreAppVersions(t *testing.T) {
	t.Parallel()
	appConfig := &fleet.EnrichedAppConfig{}
	appConfig.License = &fleet.LicenseInfo{
		Tier: fleet.TierPremium,
	}

	t.Run("app_with_two_versions_parses_both_versions_in_order", func(t *testing.T) {
		config := getTeamConfig([]string{"name", "software"})
		config += `name: Test Team
software:
  app_store_apps:
    - app_store_id: "12345"
      platform: ios
      setup_experience: true
      display_name: VPN
      versions:
        - name: Production
          self_service: true
          categories:
            - Security
          labels_exclude_any:
            - IT team
          auto_update_enabled: true
          auto_update_window_start: "00:00"
          auto_update_window_end: "04:00"
          configuration:
            path: ./production.xml
        - name: Test
          labels_include_any:
            - IT team
          configuration:
            path: ./test.xml
`
		path, basePath := createTempFile(t, "", config)
		result, err := parseGitOpsFile(path, basePath, appConfig, nopLogf)
		require.NoError(t, err)
		require.Len(t, result.Software.AppStoreApps, 1)
		app := result.Software.AppStoreApps[0]
		assert.Equal(t, "VPN", app.DisplayName)
		assert.True(t, app.InstallDuringSetup.Value)

		// list the versions of the app, the app's own fields should not add a third
		versions := app.ListVersions()
		require.Len(t, versions, 2)
		assert.Equal(t, "Production", versions[0].Name)
		assert.True(t, versions[0].SelfService)
		assert.Equal(t, []string{"Security"}, versions[0].Categories)
		assert.Equal(t, []string{"IT team"}, versions[0].LabelsExcludeAny)
		assert.True(t, *versions[0].AutoUpdateEnabled)
		assert.Equal(t, "00:00", *versions[0].AutoUpdateStartTime)
		assert.Equal(t, "04:00", *versions[0].AutoUpdateEndTime)
		assert.Equal(t, filepath.Join(basePath, "production.xml"), versions[0].Configuration.Path)
		assert.Equal(t, "Test", versions[1].Name)
		assert.False(t, versions[1].SelfService)
		assert.Equal(t, []string{"IT team"}, versions[1].LabelsIncludeAny)
		assert.Equal(t, filepath.Join(basePath, "test.xml"), versions[1].Configuration.Path)
	})

	t.Run("app_without_versions_parses_as_one_version_with_no_name", func(t *testing.T) {
		config := getTeamConfig([]string{"name", "software"})
		config += `name: Test Team
software:
  app_store_apps:
    - app_store_id: "12345"
      platform: ios
      self_service: true
      labels_include_any:
        - IT team
      configuration:
        path: ./config.xml
`
		path, basePath := createTempFile(t, "", config)
		result, err := parseGitOpsFile(path, basePath, appConfig, nopLogf)
		require.NoError(t, err)
		require.Len(t, result.Software.AppStoreApps, 1)

		versions := result.Software.AppStoreApps[0].ListVersions()
		require.Len(t, versions, 1)
		assert.Empty(t, versions[0].Name)
		assert.True(t, versions[0].SelfService)
		assert.Equal(t, []string{"IT team"}, versions[0].LabelsIncludeAny)
		assert.Equal(t, filepath.Join(basePath, "config.xml"), versions[0].Configuration.Path)
	})

	var elevenVersions string
	for i := range 11 {
		elevenVersions += fmt.Sprintf("        - name: Version %d\n", i)
	}

	invalidCases := []struct {
		name          string
		versionsYAML  string
		expectedError string
	}{
		{
			name: "version_without_name_fails",
			versionsYAML: `      versions:
        - name: Production
        - self_service: true
`,
			expectedError: `Couldn't add software ("12345"). Version 2 is missing a name.`,
		},
		{
			name: "two_versions_with_the_same_name_in_different_case_fail",
			versionsYAML: `      versions:
        - name: Production
        - name: production
`,
			expectedError: `Couldn't add software ("12345"). More than one version is named "production".`,
		},
		{
			name: "version_fields_set_on_the_app_next_to_versions_fail",
			versionsYAML: `      self_service: true
      versions:
        - name: Production
`,
			expectedError: `Couldn't add software ("12345"). self_service, labels, categories, configuration, auto-update settings, scripts, and queries can be specified only in each version when the app has versions.`,
		},
		{
			name:          "eleven_versions_fail",
			versionsYAML:  "      versions:\n" + elevenVersions,
			expectedError: `Couldn't add software ("12345"). An app can have at most 10 versions.`,
		},
		{
			name: "version_with_two_label_sets_fails",
			versionsYAML: `      versions:
        - name: Production
          labels_include_any:
            - IT team
          labels_exclude_any:
            - Sales
`,
			expectedError: `only one of "labels_include_all", "labels_exclude_any" or "labels_include_any" can be specified for app store app "12345" version "Production"`,
		},
	}
	for _, c := range invalidCases {
		t.Run(c.name, func(t *testing.T) {
			config := getTeamConfig([]string{"name", "software"})
			config += `name: Test Team
software:
  app_store_apps:
    - app_store_id: "12345"
      platform: ios
` + c.versionsYAML
			path, basePath := createTempFile(t, "", config)
			_, err := parseGitOpsFile(path, basePath, appConfig, nopLogf)
			require.ErrorContains(t, err, c.expectedError)
		})
	}
}

func TestGitOpsPolicyWithResendConfigurationProfileNamedInYAML(t *testing.T) {
	const profile = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadDisplayName</key>
	<string>Payload name</string>
	<key>PayloadIdentifier</key>
	<string>com.fleet.renamed</string>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>0B1D4B6E-0F0B-4B0E-9E7B-1F2D3C4B5A69</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
</dict>
</plist>
`
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "lib"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "lib", "renamed.mobileconfig"), []byte(profile), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "lib", "screenlock.xml"), []byte("<Replace></Replace>"), 0o644))

	config := getTeamConfig([]string{"controls", "policies"})
	config += `
controls:
  apple_settings:
    configuration_profiles:
      - path: ./lib/renamed.mobileconfig
        name: YAML name
  windows_settings:
    configuration_profiles:
      - path: ./lib/screenlock.xml
        name: Lock the screen
policies:
- name: Mac policy
  query: SELECT 1;
  resend_configuration_profile: YAML name
- name: Windows policy
  query: SELECT 1;
  resend_configuration_profile: Lock the screen
`
	yamlPath := filepath.Join(dir, "gitops.yml")
	require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

	// the YAML name is what the server stores, so it is what the policy
	// must reference; the PayloadDisplayName and file name no longer resolve
	got, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
	require.NoError(t, err)
	require.Len(t, got.Policies, 2)
	require.Equal(t, "YAML name", got.Policies[0].ResendConfigurationProfile)
	require.Equal(t, "Lock the screen", got.Policies[1].ResendConfigurationProfile)

	config = strings.Replace(config, "resend_configuration_profile: YAML name", "resend_configuration_profile: Payload name", 1)
	require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))
	_, err = parseGitOpsFile(yamlPath, dir, nil, nopLogf)
	require.Error(t, err)
	require.Contains(t, err.Error(), "Payload name")
}

func TestLabelFieldLengths(t *testing.T) {
	t.Parallel()

	labelYAML := func(name, description string) string {
		return getGlobalConfig([]string{}) + fmt.Sprintf(`
labels:
  - name: %q
    description: %q
    query: SELECT 1
    label_membership_type: dynamic`, name, description)
	}

	// 255 two-byte characters fit varchar(255), which counts characters, not bytes.
	_, err := gitOpsFromString(t, labelYAML("ok", strings.Repeat("é", 255)))
	require.NoError(t, err)

	_, err = gitOpsFromString(t, labelYAML("long description", strings.Repeat("a", 256)))
	require.ErrorContains(t, err, `label "long description" description may not exceed 255 characters`)

	_, err = gitOpsFromString(t, labelYAML(strings.Repeat("a", 256), "ok"))
	require.ErrorContains(t, err, `label "`+strings.Repeat("a", 40)+`..." name may not exceed 255 characters`)
}

func TestGitOpsPatchDeadlineSettings(t *testing.T) {
	t.Parallel()

	const prefix = `Couldn't edit patch deadline settings. `
	const daysRequired = prefix + `"days" must include at least one day.`
	const timeFormat = prefix + `"time" must be in HH:MM (24-hour) format, for example "17:00".`

	parse := func(t *testing.T, fileName, software string) (*GitOps, error) {
		exclude := []string{"name"}
		name := "name: TeamName\n"
		if fileName == "unassigned.yml" {
			exclude = append(exclude, "settings")
			name = "name: Unassigned\n"
		}
		config := getTeamConfig(exclude) + name + software
		path, base := createNamedFileOnTempDir(t, fileName, config)
		return parseGitOpsFile(path, base, premiumAppConfig(), nopLogf)
	}

	tests := []struct {
		name     string
		block    string
		wantErr  string
		wantDays []string
		wantTime string
	}{
		{name: "days missing", block: "time: \"17:00\"", wantErr: daysRequired},
		{name: "days empty list", block: "days: []\n    time: \"17:00\"", wantErr: daysRequired},
		{name: "days empty object", block: "days: {}\n    time: \"17:00\"", wantErr: prefix + `"days" must be a list of days, for example ["monday", "wednesday"].`},
		{name: "days not a list", block: "days: monday\n    time: \"17:00\"", wantErr: prefix + `"days" must be a list of days, for example ["monday", "wednesday"].`},
		{
			name:    "days invalid value",
			block:   "days: [\"Mon\"]\n    time: \"17:00\"",
			wantErr: prefix + `"days" includes an invalid value "Mon". Options are "monday", "tuesday", "wednesday", "thursday", "friday", "saturday", and "sunday".`,
		},
		{name: "days duplicate", block: "days: [monday, monday]\n    time: \"17:00\"", wantErr: prefix + `"days" includes "monday" more than once.`},
		{name: "time missing", block: "days: [monday]", wantErr: prefix + `"time" is required.`},
		{name: "time empty", block: "days: [monday]\n    time: \"\"", wantErr: prefix + `"time" is required.`},
		{name: "time 5pm", block: "days: [monday]\n    time: \"5pm\"", wantErr: timeFormat},
		{name: "time 24:00", block: "days: [monday]\n    time: \"24:00\"", wantErr: timeFormat},
		{name: "time 11:60", block: "days: [monday]\n    time: \"11:60\"", wantErr: timeFormat},
		{name: "time number 1700", block: "days: [monday]\n    time: 1700", wantErr: prefix + `"time" must be wrapped in quotes, for example "17:00".`},
		{name: "time number 17", block: "days: [monday]\n    time: 17", wantErr: prefix + `"time" must be wrapped in quotes, for example "17:00".`},
		{name: "unknown key", block: "day: [monday]\n    days: [monday]\n    time: \"17:00\"", wantErr: `unknown key "software.patch_deadline_settings.day"`},
		{name: "time without a leading zero is normalized", block: "days: [monday]\n    time: \"9:00\"", wantDays: []string{"monday"}, wantTime: "09:00"},
		{name: "unquoted time is a string", block: "days: [monday]\n    time: 17:00", wantDays: []string{"monday"}, wantTime: "17:00"},
		{
			name:     "days come back in week order",
			block:    "days: [sunday, wednesday, monday]\n    time: \"17:00\"",
			wantDays: []string{"monday", "wednesday", "sunday"},
			wantTime: "17:00",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g, err := parse(t, "team.yml", "software:\n  patch_deadline_settings:\n    "+tc.block+"\n")
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, g.Software.PatchDeadlineSettings)
			assert.Equal(t, tc.wantDays, g.Software.PatchDeadlineSettings.Days)
			assert.Equal(t, tc.wantTime, g.Software.PatchDeadlineSettings.Time)
		})
	}

	t.Run("empty block reports the missing days", func(t *testing.T) {
		t.Parallel()
		_, err := parse(t, "team.yml", "software:\n  patch_deadline_settings: {}\n")
		require.ErrorContains(t, err, daysRequired)
	})

	t.Run("null behaves like an omitted key", func(t *testing.T) {
		t.Parallel()
		g, err := parse(t, "team.yml", "software:\n  patch_deadline_settings: null\n")
		require.NoError(t, err)
		assert.Nil(t, g.Software.PatchDeadlineSettings)
	})

	t.Run("omitted key leaves settings nil", func(t *testing.T) {
		t.Parallel()
		g, err := parse(t, "team.yml", "software:\n")
		require.NoError(t, err)
		assert.Nil(t, g.Software.PatchDeadlineSettings)
	})

	t.Run("unassigned file accepts the settings", func(t *testing.T) {
		t.Parallel()
		g, err := parse(t, "unassigned.yml", "software:\n  patch_deadline_settings:\n    days: [friday]\n    time: \"08:30\"\n")
		require.NoError(t, err)
		require.NotNil(t, g.Software.PatchDeadlineSettings)
		assert.Equal(t, []string{"friday"}, g.Software.PatchDeadlineSettings.Days)
		assert.Equal(t, "08:30", g.Software.PatchDeadlineSettings.Time)
	})

	t.Run("global file rejects the settings", func(t *testing.T) {
		t.Parallel()
		config := getGlobalConfig(nil) + "software:\n  patch_deadline_settings:\n    days: [monday]\n    time: \"17:00\"\n"
		path, base := createNamedFileOnTempDir(t, "default.yml", config)
		_, err := parseGitOpsFile(path, base, premiumAppConfig(), nopLogf)
		require.ErrorContains(t, err, "'software' cannot be set on global file")
	})
}

func TestMicrosoftStoreAppScripts(t *testing.T) {
	appConfig := &fleet.EnrichedAppConfig{}
	appConfig.License = &fleet.LicenseInfo{Tier: fleet.TierPremium}

	setup := func(t *testing.T, software string, extraFiles map[string]string) (string, string) {
		dir := t.TempDir()
		files := map[string]string{
			"scripts/install.ps1":   "Write-Host $FLEET_SECRET_STORE_TOKEN",
			"scripts/uninstall.ps1": "Write-Host uninstall",
			"scripts/post.ps1":      "Write-Host post",
			"queries/pre.yml":       "- name: pre\n  query: SELECT 1;\n",
		}
		maps.Copy(files, extraFiles)
		for name, content := range files {
			require.NoError(t, os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644))
		}
		config := getTeamConfig([]string{"software"}) + "software:\n  app_store_apps:\n" + software
		path := filepath.Join(dir, "fleet.yml")
		require.NoError(t, os.WriteFile(path, []byte(config), 0o644))
		return path, dir
	}
	const allScripts = `      install_script:
        path: ./scripts/install.ps1
      uninstall_script:
        path: ./scripts/uninstall.ps1
      pre_install_query:
        path: ./queries/pre.yml
      post_install_script:
        path: ./scripts/post.ps1
`

	t.Run("single_version_scripts_resolve_and_gather_secrets", func(t *testing.T) {
		t.Setenv("FLEET_SECRET_STORE_TOKEN", "token")
		path, dir := setup(t, `    - app_store_id: "9nblggh4nns1"
      platform: windows
`+allScripts, nil)
		result, err := parseGitOpsFile(path, dir, appConfig, nopLogf)
		require.NoError(t, err)
		require.Len(t, result.Software.AppStoreApps, 1)
		app := result.Software.AppStoreApps[0]
		assert.Equal(t, "9nblggh4nns1", app.AppStoreID)
		versions := app.ListVersions()
		require.Len(t, versions, 1)
		assert.Equal(t, filepath.Join(dir, "scripts/install.ps1"), versions[0].InstallScript.Path)
		assert.Equal(t, filepath.Join(dir, "scripts/uninstall.ps1"), versions[0].UninstallScript.Path)
		assert.Equal(t, filepath.Join(dir, "queries/pre.yml"), versions[0].PreInstallQuery.Path)
		assert.Equal(t, filepath.Join(dir, "scripts/post.ps1"), versions[0].PostInstallScript.Path)
		assert.Equal(t, "token", result.FleetSecrets["FLEET_SECRET_STORE_TOKEN"])
	})

	t.Run("windows_id_keeps_its_casing_at_parse", func(t *testing.T) {
		path, dir := setup(t, `    - app_store_id: "not_a_valid_app_lowercase"
      platform: windows
`, nil)
		result, err := parseGitOpsFile(path, dir, appConfig, nopLogf)
		require.NoError(t, err)
		require.Len(t, result.Software.AppStoreApps, 1)
		assert.Equal(t, "not_a_valid_app_lowercase", result.Software.AppStoreApps[0].AppStoreID)
	})

	t.Run("versions_carry_their_own_scripts", func(t *testing.T) {
		t.Setenv("FLEET_SECRET_STORE_TOKEN", "token")
		path, dir := setup(t, `    - app_store_id: "9NBLGGH4NNS1"
      platform: windows
      versions:
        - name: Production
          install_script:
            path: ./scripts/install.ps1
        - name: Test
          post_install_script:
            path: ./scripts/post.ps1
`, nil)
		result, err := parseGitOpsFile(path, dir, appConfig, nopLogf)
		require.NoError(t, err)
		versions := result.Software.AppStoreApps[0].ListVersions()
		require.Len(t, versions, 2)
		assert.Equal(t, filepath.Join(dir, "scripts/install.ps1"), versions[0].InstallScript.Path)
		assert.Empty(t, versions[0].PostInstallScript.Path)
		assert.Empty(t, versions[1].InstallScript.Path)
		assert.Equal(t, filepath.Join(dir, "scripts/post.ps1"), versions[1].PostInstallScript.Path)
		assert.Equal(t, "token", result.FleetSecrets["FLEET_SECRET_STORE_TOKEN"])
	})

	t.Run("path_referenced_entry_resolves_against_its_file", func(t *testing.T) {
		t.Setenv("FLEET_SECRET_STORE_TOKEN", "token")
		path, dir := setup(t, "    - path: ./lib/apps.yml\n", map[string]string{
			"lib/apps.yml": `- app_store_id: "9nblggh4nns1"
  platform: windows
  versions:
    - name: Production
      install_script:
        path: ../scripts/install.ps1
      pre_install_query:
        path: ../queries/pre.yml
`,
		})
		result, err := parseGitOpsFile(path, dir, appConfig, nopLogf)
		require.NoError(t, err)
		app := result.Software.AppStoreApps[0]
		assert.Equal(t, "9nblggh4nns1", app.AppStoreID)
		assert.Equal(t, filepath.Join(dir, "scripts/install.ps1"), app.Versions[0].InstallScript.Path)
		assert.Equal(t, filepath.Join(dir, "queries/pre.yml"), app.Versions[0].PreInstallQuery.Path)
		assert.Equal(t, "token", result.FleetSecrets["FLEET_SECRET_STORE_TOKEN"])
	})

	t.Run("unset_secret_in_store_script_fails", func(t *testing.T) {
		path, dir := setup(t, `    - app_store_id: "9NBLGGH4NNS1"
      platform: windows
      install_script:
        path: ./scripts/install.ps1
`, map[string]string{"scripts/install.ps1": "Write-Host $FLEET_SECRET_NOT_SET_FOR_STORE_TEST"})
		_, err := parseGitOpsFile(path, dir, appConfig, nopLogf)
		require.ErrorContains(t, err, fmt.Sprintf(`Couldn't apply (app_store_id "9NBLGGH4NNS1"). failed to lookup environment secrets for %s`, filepath.Join(dir, "scripts/install.ps1")))
		require.ErrorContains(t, err, `environment variable "FLEET_SECRET_NOT_SET_FOR_STORE_TEST" not set`)
	})

	t.Run("unknown_platform_skips_script_rule", func(t *testing.T) {
		path, dir := setup(t, `    - app_store_id: "1091189122"
      platform: macos
`+allScripts, nil)
		_, err := parseGitOpsFile(path, dir, appConfig, nopLogf)
		require.NoError(t, err)
	})

	t.Run("apple_app_without_platform_is_unchanged", func(t *testing.T) {
		path, dir := setup(t, `    - app_store_id: "1091189122"
      self_service: true
`, nil)
		result, err := parseGitOpsFile(path, dir, appConfig, nopLogf)
		require.NoError(t, err)
		app := result.Software.AppStoreApps[0]
		assert.Equal(t, "1091189122", app.AppStoreID)
		assert.Empty(t, app.Platform)
		assert.True(t, app.SelfService)
	})

	t.Run("policy_app_store_id_matches_store_app_case_insensitively", func(t *testing.T) {
		dir := t.TempDir()
		config := getTeamConfig([]string{"software", "policies"}) + `software:
  app_store_apps:
    - app_store_id: "9nblggh4nns1"
      platform: windows
policies:
  - name: Install the app
    query: SELECT 1;
    install_software:
      app_store_id: "9nblGGH4nns1"
`
		path := filepath.Join(dir, "fleet.yml")
		require.NoError(t, os.WriteFile(path, []byte(config), 0o644))
		result, err := parseGitOpsFile(path, dir, appConfig, nopLogf)
		require.NoError(t, err)
		require.Len(t, result.Policies, 1)
		assert.Equal(t, "9nblggh4nns1", result.Policies[0].InstallSoftware.Other.AppStoreID)
	})

	invalidCases := []struct {
		name     string
		software string
		files    map[string]string
		// expected is a list of exact error lines; {dir} is replaced with the test directory.
		expected []string
	}{
		{
			name: "store_id_without_platform",
			software: `    - app_store_id: "9NBLGGH4NNS1"
`,
			expected: []string{`Couldn't apply (app_store_id "9NBLGGH4NNS1"). platform is required for Microsoft Store apps.`},
		},
		{
			name: "install_script_on_ios",
			software: `    - app_store_id: "1091189122"
      platform: ios
      install_script:
        path: ./scripts/install.ps1
`,
			expected: []string{`Couldn't apply (app_store_id "1091189122"). install_script isn't supported for iOS apps, because scripts aren't supported on mobile.`},
		},
		{
			name: "install_and_uninstall_script_on_tvos",
			software: `    - app_store_id: "1091189122"
      platform: tvos
      install_script:
        path: ./scripts/install.ps1
      uninstall_script:
        path: ./scripts/uninstall.ps1
`,
			expected: []string{
				`Couldn't apply (app_store_id "1091189122"). install_script isn't supported for tvOS apps, because scripts aren't supported on Apple TV.`,
				`Couldn't apply (app_store_id "1091189122"). uninstall_script isn't supported for tvOS apps, because scripts aren't supported on Apple TV.`,
			},
		},
		{
			name: "pre_install_query_on_ipados",
			software: `    - app_store_id: "1091189122"
      platform: ipados
      pre_install_query:
        path: ./queries/pre.yml
`,
			expected: []string{`Couldn't apply (app_store_id "1091189122"). pre_install_query isn't supported for iPadOS apps, because queries aren't supported on mobile.`},
		},
		{
			name: "script_on_apple_app_without_platform_names_macos",
			software: `    - app_store_id: "1091189122"
      uninstall_script:
        path: ./scripts/uninstall.ps1
`,
			expected: []string{`Couldn't apply (app_store_id "1091189122"). uninstall_script isn't supported for macOS App Store apps. To customize how a macOS app installs and uninstalls, add it as a custom package (packages) or Fleet-maintained app (fleet_maintained_apps) instead.`},
		},
		{
			name: "script_on_each_android_version",
			software: `    - app_store_id: "com.example.app"
      platform: android
      versions:
        - name: Production
          post_install_script:
            path: ./scripts/post.ps1
        - name: Test
          post_install_script:
            path: ./scripts/post.ps1
`,
			expected: []string{
				`Couldn't apply (app_store_id "com.example.app"). post_install_script isn't supported for Android apps, because scripts aren't supported on mobile.`,
				`Couldn't apply (app_store_id "com.example.app"). post_install_script isn't supported for Android apps, because scripts aren't supported on mobile.`,
			},
		},
		{
			name: "configuration_on_windows",
			software: `    - app_store_id: "9NBLGGH4NNS1"
      platform: windows
      versions:
        - name: Production
          configuration:
            path: ./config.json
`,
			expected: []string{`Couldn't apply (app_store_id "9NBLGGH4NNS1"). Microsoft Store apps don't support configurations.`},
		},
		{
			name: "location_on_windows",
			software: `    - app_store_id: "9NBLGGH4NNS1"
      platform: windows
      location: ca
`,
			expected: []string{`Couldn't apply (app_store_id "9NBLGGH4NNS1"). location isn't supported for Microsoft Store apps.`},
		},
		{
			name: "app_level_script_next_to_versions",
			software: `    - app_store_id: "9NBLGGH4NNS1"
      platform: windows
      install_script:
        path: ./scripts/install.ps1
      versions:
        - name: Production
`,
			expected: []string{`Couldn't add software ("9NBLGGH4NNS1"). self_service, labels, categories, configuration, auto-update settings, scripts, and queries can be specified only in each version when the app has versions.`},
		},
		{
			name: "missing_script_and_query_files",
			software: `    - app_store_id: "9NBLGGH4NNS1"
      platform: windows
      uninstall_script:
        path: ./scripts/missing.ps1
      pre_install_query:
        path: ./queries/missing.yml
`,
			expected: []string{
				`Couldn't apply (app_store_id "9NBLGGH4NNS1"). Unable to read uninstall_script file {dir}/scripts/missing.ps1.`,
				`Couldn't apply (app_store_id "9NBLGGH4NNS1"). Unable to read pre_install_query file {dir}/queries/missing.yml.`,
			},
		},
		{
			name: "missing_file_in_path_referenced_entry",
			software: `    - path: ./lib/apps.yml
`,
			files: map[string]string{"lib/apps.yml": `- app_store_id: "9NBLGGH4NNS1"
  platform: windows
  versions:
    - name: Production
      post_install_script:
        path: ./missing.ps1
`},
			expected: []string{`Couldn't apply (app_store_id "9NBLGGH4NNS1"). Unable to read post_install_script file {dir}/lib/missing.ps1.`},
		},
	}
	for _, c := range invalidCases {
		t.Run(c.name, func(t *testing.T) {
			path, dir := setup(t, c.software, c.files)
			_, err := parseGitOpsFile(path, dir, appConfig, nopLogf)
			require.Error(t, err)
			var merr *multierror.Error
			require.ErrorAs(t, err, &merr)
			var got []string
			for _, e := range merr.Errors {
				got = append(got, e.Error())
			}
			var want []string
			for _, e := range c.expected {
				want = append(want, strings.ReplaceAll(e, "{dir}", dir))
			}
			assert.Equal(t, want, got)
		})
	}
}

// diskEncryptionMobileconfig builds a profile with one payload per type; a type may carry extra plist keys after a "|".
func diskEncryptionMobileconfig(payloadTypes ...string) string {
	var payloads string
	for i, pt := range payloadTypes {
		pt, extra, _ := strings.Cut(pt, "|")
		payloads += fmt.Sprintf(`<dict><key>PayloadType</key><string>%s</string><key>PayloadIdentifier</key><string>p%d</string><key>PayloadUUID</key><string>u%d</string><key>PayloadVersion</key><integer>1</integer>%s</dict>`, pt, i, i, extra)
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>PayloadContent</key><array>` + payloads + `</array>
<key>PayloadDisplayName</key><string>DE</string>
<key>PayloadIdentifier</key><string>com.example.de</string>
<key>PayloadType</key><string>Configuration</string>
<key>PayloadUUID</key><string>top</string>
<key>PayloadVersion</key><integer>1</integer>
</dict></plist>`
}

func TestGitOpsDiskEncryptionProfileConflict(t *testing.T) {
	t.Parallel()

	const (
		blocked   = `<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/BitLocker/SystemDrivesRequireStartupAuthentication</LocURI></Target></Item></Replace>`
		allowed   = `<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/BitLocker/FixedDrivesRequireEncryption</LocURI></Target></Item></Replace>`
		enforced  = "controls.%s_settings.configuration_profiles[]: %q: " + fleet.DiskEncryptionAlreadyEnforcedErrorMessage
		escrowMsg = "controls.apple_settings.configuration_profiles[]: %q: " + fleet.DiskEncryptionEscrowAlreadyOnErrorMessage
	)
	files := map[string]string{
		"fv.mobileconfig":            diskEncryptionMobileconfig(mobileconfig.FleetFileVaultPayloadType),
		"fv.xml":                     diskEncryptionMobileconfig(mobileconfig.FleetFileVaultPayloadType),
		"escrow.mobileconfig":        diskEncryptionMobileconfig(mobileconfig.FleetRecoveryKeyEscrowPayloadType),
		"other.mobileconfig":         diskEncryptionMobileconfig("com.apple.security.scep"),
		"broken.mobileconfig":        "not a plist",
		"decl.json":                  `{"Type":"com.apple.configuration.passcode.settings","Identifier":"x","Payload":{}}`,
		"blocked.xml":                blocked,
		"allowed.xml":                allowed,
		"mcx-destroy.mobileconfig":   diskEncryptionMobileconfig(mobileconfig.FleetCustomSettingsPayloadType + "|<key>DestroyFVKeyOnStandby</key><false/>"),
		"mcx-dontallow.mobileconfig": diskEncryptionMobileconfig(mobileconfig.FleetCustomSettingsPayloadType + "|<key>dontAllowFDEEnable</key><true/>"),
		"mcx-other.mobileconfig":     diskEncryptionMobileconfig(mobileconfig.FleetCustomSettingsPayloadType + "|<key>dontAllowFDEDisable</key><true/>"),
		"unset-env.mobileconfig":     strings.Replace(diskEncryptionMobileconfig(mobileconfig.FleetFileVaultPayloadType), "<string>DE</string>", "<string>$GITOPS_TEST_UNSET_VAR</string>", 1),
	}

	cases := []struct {
		name     string
		file     string // gitops.yml (global = Unassigned), fleet.yml, or unassigned.yml
		controls string
		// controlsFile moves the controls into a separate file referenced by controls.path.
		controlsFile bool
		wantErr      string
	}{
		{
			name:     "macOS enforcement with FileVault profile",
			controls: "apple_settings:\n    enable_disk_encryption: true\n    configuration_profiles:\n      - path: fv.mobileconfig\n",
			wantErr:  fmt.Sprintf(enforced, "apple", "fv.mobileconfig"),
		},
		{
			name:     "macOS enforcement with FileVault profile with .xml extension",
			controls: "apple_settings:\n    enable_disk_encryption: true\n    configuration_profiles:\n      - path: fv.xml\n",
			wantErr:  fmt.Sprintf(enforced, "apple", "fv.xml"),
		},
		{
			name:     "custom profile name is used",
			controls: "apple_settings:\n    enable_disk_encryption: true\n    configuration_profiles:\n      - path: fv.mobileconfig\n        name: My FileVault\n",
			wantErr:  fmt.Sprintf(enforced, "apple", "My FileVault"),
		},
		{
			name:     "macOS escrow with escrow profile",
			controls: "apple_settings:\n    enable_escrow_disk_encryption_key: true\n    configuration_profiles:\n      - path: escrow.mobileconfig\n",
			wantErr:  fmt.Sprintf(escrowMsg, "escrow.mobileconfig"),
		},
		{
			name:     "macOS enforcement with escrow profile reports enforcement",
			controls: "apple_settings:\n    enable_disk_encryption: true\n    enable_escrow_disk_encryption_key: true\n    configuration_profiles:\n      - path: escrow.mobileconfig\n",
			wantErr:  fmt.Sprintf(enforced, "apple", "escrow.mobileconfig"),
		},
		{
			name:     "macOS enforcement with MCX DestroyFVKeyOnStandby",
			controls: "apple_settings:\n    enable_disk_encryption: true\n    configuration_profiles:\n      - path: mcx-destroy.mobileconfig\n",
			wantErr:  fmt.Sprintf(enforced, "apple", "mcx-destroy.mobileconfig"),
		},
		{
			name:     "macOS enforcement with MCX dontAllowFDEEnable",
			controls: "apple_settings:\n    enable_disk_encryption: true\n    configuration_profiles:\n      - path: mcx-dontallow.mobileconfig\n",
			wantErr:  fmt.Sprintf(enforced, "apple", "mcx-dontallow.mobileconfig"),
		},
		{
			name:     "macOS enforcement with MCX dontAllowFDEDisable only",
			controls: "apple_settings:\n    enable_disk_encryption: true\n    configuration_profiles:\n      - path: mcx-other.mobileconfig\n",
		},
		{
			name:     "macOS enforcement with profile from a glob",
			controls: "apple_settings:\n    enable_disk_encryption: true\n    configuration_profiles:\n      - paths: escrow*.mobileconfig\n",
			wantErr:  fmt.Sprintf(enforced, "apple", "escrow.mobileconfig"),
		},
		{
			name:         "controls in a separate file",
			controlsFile: true,
			controls:     "apple_settings:\n    enable_disk_encryption: true\n    configuration_profiles:\n      - path: fv.mobileconfig\n",
			wantErr:      fmt.Sprintf(enforced, "apple", "fv.mobileconfig"),
		},
		{
			name:     "profile with an unset env var is left to the upload",
			controls: "apple_settings:\n    enable_disk_encryption: true\n    configuration_profiles:\n      - path: unset-env.mobileconfig\n",
		},
		{
			name:     "macOS escrow alone with FileVault-only profile",
			controls: "apple_settings:\n    enable_escrow_disk_encryption_key: true\n    configuration_profiles:\n      - path: fv.mobileconfig\n",
		},
		{
			name:     "macOS enforcement with unrelated, unparseable and declaration profiles",
			controls: "apple_settings:\n    enable_disk_encryption: true\n    configuration_profiles:\n      - path: other.mobileconfig\n      - path: broken.mobileconfig\n      - path: decl.json\n",
		},
		{
			name:     "macOS off with FileVault profile",
			controls: "apple_settings:\n    configuration_profiles:\n      - path: fv.mobileconfig\n",
		},
		{
			name:     "Windows enforcement with blocked BitLocker profile",
			controls: "windows_settings:\n    enable_disk_encryption: true\n    configuration_profiles:\n      - path: allowed.xml\n      - path: blocked.xml\n",
			wantErr:  fmt.Sprintf(enforced, "windows", "blocked.xml"),
		},
		{
			name:     "Windows enforcement with allowlisted profile",
			controls: "windows_settings:\n    enable_disk_encryption: true\n    configuration_profiles:\n      - path: allowed.xml\n",
		},
		{
			name:     "Windows enforcement doesn't check Apple profiles",
			controls: "windows_settings:\n    enable_disk_encryption: true\n  apple_settings:\n    configuration_profiles:\n      - path: fv.mobileconfig\n",
		},
		{
			name:     "deprecated key with FileVault profile",
			controls: "enable_disk_encryption: true\n  apple_settings:\n    configuration_profiles:\n      - path: fv.mobileconfig\n",
			wantErr:  fmt.Sprintf(enforced, "apple", "fv.mobileconfig"),
		},
		{
			name:     "deprecated key with blocked BitLocker profile",
			controls: "enable_disk_encryption: true\n  windows_settings:\n    configuration_profiles:\n      - path: blocked.xml\n",
			wantErr:  fmt.Sprintf(enforced, "windows", "blocked.xml"),
		},
		{
			name:     "deprecated key off with FileVault profile",
			controls: "enable_disk_encryption: false\n  apple_settings:\n    configuration_profiles:\n      - path: fv.mobileconfig\n",
		},
		{
			name:     "fleet file",
			file:     "fleet.yml",
			controls: "apple_settings:\n    enable_disk_encryption: true\n    configuration_profiles:\n      - path: fv.mobileconfig\n",
			wantErr:  fmt.Sprintf(enforced, "apple", "fv.mobileconfig"),
		},
		{
			name:     "unassigned.yml",
			file:     "unassigned.yml",
			controls: "windows_settings:\n    enable_disk_encryption: true\n    configuration_profiles:\n      - path: blocked.xml\n",
			wantErr:  fmt.Sprintf(enforced, "windows", "blocked.xml"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for name, contents := range files {
				require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o644))
			}
			var config string
			switch tc.file {
			case "", "gitops.yml":
				tc.file = "gitops.yml"
				config = getGlobalConfig([]string{"controls"})
			case "fleet.yml":
				config = getTeamConfig([]string{"controls"})
			case "unassigned.yml":
				config = getTeamConfig([]string{"controls", "name", "settings"}) + "name: Unassigned\n"
			}
			if tc.controlsFile {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "controls.yml"), []byte(strings.ReplaceAll("  "+tc.controls, "\n  ", "\n")[2:]), 0o644))
				config += "controls:\n  path: ./controls.yml\n"
			} else {
				config += "controls:\n  " + tc.controls
			}
			yamlPath := filepath.Join(dir, tc.file)
			require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

			_, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// Not parallel: t.Setenv.
func TestGitOpsDiskEncryptionProfileConflictSecret(t *testing.T) {
	t.Setenv("FLEET_SECRET_BL_NODE", "./Device/Vendor/MSFT/BitLocker/SystemDrivesRequireStartupAuthentication")
	// Escaped like the server does, so the XML stays valid and the target after it is still read.
	t.Setenv("FLEET_SECRET_AMP", "a&b<c")
	t.Setenv("FLEET_SECRET_WHOLE_PROFILE", diskEncryptionMobileconfig(mobileconfig.FleetFileVaultPayloadType))

	cases := []struct {
		name, file, contents, platform string
	}{
		{"secret LocURI", "bl.xml", `<Replace><Item><Target><LocURI>$FLEET_SECRET_BL_NODE</LocURI></Target></Item></Replace>`, "windows"},
		{
			"secret needing XML escaping", "amp.xml",
			`<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Policy/Config/X</LocURI></Target><Data>$FLEET_SECRET_AMP</Data></Item></Replace>` +
				`<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/BitLocker/SystemDrivesRequireStartupAuthentication</LocURI></Target></Item></Replace>`,
			"windows",
		},
		{"whole-profile secret", "whole.mobileconfig", "$FLEET_SECRET_WHOLE_PROFILE", "apple"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.contents), 0o644))
			config := getGlobalConfig([]string{"controls"}) + fmt.Sprintf(
				"controls:\n  %s_settings:\n    enable_disk_encryption: true\n    configuration_profiles:\n      - path: %s\n", tc.platform, tc.file)
			yamlPath := filepath.Join(dir, "gitops.yml")
			require.NoError(t, os.WriteFile(yamlPath, []byte(config), 0o644))

			_, err := parseGitOpsFile(yamlPath, dir, nil, nopLogf)
			require.ErrorContains(t, err, fmt.Sprintf("controls.%s_settings.configuration_profiles[]: %q: %s", tc.platform, tc.file, fleet.DiskEncryptionAlreadyEnforcedErrorMessage))
		})
	}
}
