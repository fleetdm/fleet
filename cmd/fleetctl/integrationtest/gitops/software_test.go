package gitops

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/cmd/fleetctl/fleetctl"
	"github.com/fleetdm/fleet/v4/cmd/fleetctl/fleetctl/fleetctltest"
	"github.com/fleetdm/fleet/v4/cmd/fleetctl/fleetctl/testing_utils"
	"github.com/fleetdm/fleet/v4/pkg/file"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/vpp"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/ghodss/yaml"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	teamName = "Team Test"
)

func TestGitOpsTeamSoftwareInstallers(t *testing.T) {
	dev_mode.SetOverride("FLEET_DEV_BATCH_RETRY_INTERVAL", "1ms", t)
	testing_utils.StartSoftwareInstallerServer(t)
	testing_utils.StartAndServeVPPServer(t)

	cases := []struct {
		file    string
		wantErr string
	}{
		{"testdata/gitops/team_software_installer_not_found.yml", "Please make sure that URLs are reachable from your Fleet server."},
		{"testdata/gitops/team_software_installer_install_script_secret.yml", "environment variable \"FLEET_SECRET_NAME\" not set"},
		{"testdata/gitops/team_software_installer_unsupported.yml", "The file's content doesn't match a supported installer format. Supported types: .pkg, .msi, .exe, .zip, .deb, .rpm, .tar.gz, .sh, .py, .ipa or .ps1."},
		{"testdata/gitops/team_software_installer_too_large.yml", "The maximum file size is 513MiB"},
		{"testdata/gitops/team_software_installer_valid.yml", ""},
		{"testdata/gitops/team_software_installer_subdir.yml", ""},
		{"testdata/gitops/subdir/team_software_installer_valid.yml", ""},
		{"testdata/gitops/team_software_installer_valid_apply.yml", ""},
		{"testdata/gitops/team_software_installer_pre_condition_multiple_queries.yml", "should have only one query."},
		{"testdata/gitops/team_software_installer_pre_condition_multiple_queries_apply.yml", "should have only one query."},
		{"testdata/gitops/team_software_installer_pre_condition_not_found.yml", "no such file or directory"},
		{"testdata/gitops/team_software_installer_install_not_found.yml", "no such file or directory"},
		{"testdata/gitops/team_software_installer_uninstall_not_found.yml", "no such file or directory"},
		{"testdata/gitops/team_software_installer_post_install_not_found.yml", "no such file or directory"},
		{"testdata/gitops/team_software_installer_no_url.yml", "at least one of hash_sha256 or url is required for each software package"},
		{"testdata/gitops/team_software_installer_no_url_multi.yml", "multi_missing_url.yml, list item #1"},
		{
			"testdata/gitops/team_software_installer_invalid_self_service_value.yml",
			"Couldn't edit \"../../fleetctl/testdata/gitops/team_software_installer_invalid_self_service_value.yml\" at \"software.packages.0.self_service\", expected type bool but got string",
		},
		{
			"testdata/gitops/team_software_installer_invalid_both_include_exclude.yml",
			`only one of "labels_include_all", "labels_exclude_any" or "labels_include_any" can be specified`,
		},
		{"testdata/gitops/team_software_installer_valid_include.yml", ""},
		{"testdata/gitops/team_software_installer_valid_exclude.yml", ""},
		{"testdata/gitops/team_software_installer_valid_include_all.yml", ""},
		{
			"testdata/gitops/team_software_installer_invalid_unknown_label.yml",
			"Please create the missing labels, or update your settings to not refer to these labels.",
		},
		// display_name tests
		{"testdata/gitops/team_software_installer_with_display_name.yml", ""},
		{"testdata/gitops/team_software_installer_display_name_too_long.yml", "display_name is too long (max 255 characters)"},
		{"testdata/gitops/team_software_app_store_display_name_too_long.yml", "display_name is too long (max 255 characters)"},
		// team tests for setup experience software/script
		{"testdata/gitops/team_setup_software_valid.yml", ""},
		{"testdata/gitops/team_setup_software_on_package.yml", ""},
		{"testdata/gitops/team_setup_software_defined_in_conflicting_places.yml", " Setup experience may only be specified directly on software or within setup_experience, but not both."},
		{"testdata/gitops/team_setup_software_defined_in_conflicting_places_vpp.yml", " Setup experience may only be specified directly on software or within setup_experience, but not both."},
		{"testdata/gitops/team_setup_software_invalid_script.yml", "no_such_script.sh: no such file"},
		{"testdata/gitops/team_setup_software_invalid_software_package.yml", "no_such_software.yml\" does not exist for that fleet"},
		{"testdata/gitops/team_setup_software_invalid_vpp_app.yml", "\"no_such_app\" does not exist for that fleet"},
		{"testdata/gitops/team_software_installer_valid_ipa.yml", ""},
		{"testdata/gitops/team_software_installer_subdir_ipa.yml", ""},
	}
	for _, c := range cases {
		c.file = filepath.Join("../../fleetctl", c.file)
		t.Run(filepath.Base(c.file), func(t *testing.T) {
			ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
			tokExpire := time.Now().Add(time.Hour)
			token, err := test.CreateVPPTokenEncoded(tokExpire, "fleet", "ca")
			require.NoError(t, err)

			ds.SetTeamVPPAppsFunc = func(ctx context.Context, teamID *uint, adamIDs []fleet.VPPAppTeam, _ map[string]uint) (bool, error) {
				return false, nil
			}
			ds.GetVPPAppsFunc = func(ctx context.Context, teamID *uint) ([]fleet.VPPAppResponse, error) {
				return []fleet.VPPAppResponse{}, nil
			}
			ds.BatchInsertVPPAppsFunc = func(ctx context.Context, apps []*fleet.VPPApp) error {
				return nil
			}
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
				return []*fleet.VPPTokenDB{{
					ID:          1,
					OrgName:     "Fleet",
					Location:    "Earth",
					RenewDate:   tokExpire,
					Token:       string(token),
					Teams:       []fleet.TeamTuple{},
					CountryCode: "us",
				}}, nil
			}

			ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
				return []*fleet.LabelSpec{
					{
						Name:                "a",
						Description:         "A global label",
						LabelMembershipType: fleet.LabelMembershipTypeManual,
						Hosts:               []string{"host2", "host3"},
					},
					{
						Name:                "b",
						Description:         "Another label",
						LabelMembershipType: fleet.LabelMembershipTypeDynamic,
						Query:               "SELECT 1 from osquery_info",
					},
				}, nil
			}

			labelToIDs := map[string]uint{
				fleet.BuiltinLabelMacOS14Plus: 1,
				"a":                           2,
				"b":                           3,
			}
			ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
				// for this test, recognize labels a and b (as well as the built-in macos 14+ one)
				ret := make(map[string]uint)
				for _, lbl := range names {
					id, ok := labelToIDs[lbl]
					if ok {
						ret[lbl] = id
					}
				}
				return ret, nil
			}
			ds.GetTeamsWithInstallerByHashFunc = func(ctx context.Context, sha256, url string) (map[uint][]*fleet.ExistingSoftwareInstaller, error) {
				return map[uint][]*fleet.ExistingSoftwareInstaller{}, nil
			}
			ds.GetInstallerByTeamAndURLFunc = func(ctx context.Context, teamID *uint, url string) (*fleet.ExistingSoftwareInstaller, error) {
				return nil, nil
			}
			ds.GetSoftwareCategoryNameToIDMapFunc = func(ctx context.Context, teamID uint, names []string) (map[string]uint, error) {
				return map[string]uint{}, nil
			}

			ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
				return []*fleet.CertificateTemplateResponseSummary{}, &fleet.PaginationMetadata{}, nil
			}

			ds.ListCertificateAuthoritiesFunc = func(ctx context.Context) ([]*fleet.CertificateAuthoritySummary, error) {
				return nil, nil
			}
			ds.InsertOrReplaceMDMConfigAssetFunc = func(ctx context.Context, asset fleet.MDMConfigAsset) error {
				return nil
			}
			ds.HardDeleteMDMConfigAssetFunc = func(ctx context.Context, assetName fleet.MDMAssetName) error {
				return nil
			}

			if dir := filepath.Dir(c.file); filepath.Base(dir) == "subdir" {
				// It references files next to its directory.
				t.Chdir(filepath.Dir(dir))
				c.file = filepath.Join("subdir", filepath.Base(c.file))
			}
			_, err = fleetctltest.RunAppNoChecks([]string{"gitops", "-f", c.file})
			if c.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, c.wantErr)
			}
		})
	}
}

func TestGitOpsTeamSoftwareInstallersQueryEnv(t *testing.T) {
	testing_utils.StartSoftwareInstallerServer(t)
	ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

	t.Setenv("QUERY_VAR", "IT_WORKS")

	ds.BatchSetSoftwareInstallersFunc = func(ctx context.Context, tmID *uint, installers []*fleet.UploadSoftwareInstallerPayload) ([]uint, error) {
		if len(installers) != 0 && installers[0].PreInstallQuery != "select IT_WORKS" {
			return nil, fmt.Errorf("Missing env var, got %s", installers[0].PreInstallQuery)
		}
		return nil, nil
	}
	ds.BatchSetInHouseAppsInstallersFunc = func(ctx context.Context, tmID *uint, installers []*fleet.UploadSoftwareInstallerPayload) error {
		return nil
	}
	ds.GetSoftwareInstallersFunc = func(ctx context.Context, tmID uint) ([]fleet.SoftwarePackageResponse, error) {
		return nil, nil
	}
	ds.GetTeamsWithInstallerByHashFunc = func(ctx context.Context, sha256, url string) (map[uint][]*fleet.ExistingSoftwareInstaller, error) {
		return map[uint][]*fleet.ExistingSoftwareInstaller{}, nil
	}
	ds.GetInstallerByTeamAndURLFunc = func(ctx context.Context, teamID *uint, url string) (*fleet.ExistingSoftwareInstaller, error) {
		return nil, nil
	}
	ds.GetSoftwareCategoryNameToIDMapFunc = func(ctx context.Context, teamID uint, names []string) (map[string]uint, error) {
		return map[string]uint{}, nil
	}

	ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
		return []*fleet.CertificateTemplateResponseSummary{}, &fleet.PaginationMetadata{}, nil
	}

	ds.ListCertificateAuthoritiesFunc = func(ctx context.Context) ([]*fleet.CertificateAuthoritySummary, error) {
		return nil, nil
	}

	_, err := fleetctltest.RunAppNoChecks([]string{"gitops", "-f", "../../fleetctl/testdata/gitops/team_software_installer_valid_env_query.yml"})
	require.NoError(t, err)
}

// gitops --dry-run with software.packages: [] must short-circuit on the server
// and not exercise any of the batch-set or installer-validation datastore paths.
// See ee/server/service/software_installers.go::BatchSetSoftwareInstallers.
func TestGitOpsTeamSoftwareInstallersEmptyPackagesDryRun(t *testing.T) {
	ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

	ds.BatchSetSoftwareInstallersFunc = func(ctx context.Context, tmID *uint, installers []*fleet.UploadSoftwareInstallerPayload) ([]uint, error) {
		t.Errorf("BatchSetSoftwareInstallers must not be called for dry-run with empty packages")
		return nil, nil
	}
	ds.GetTeamsWithInstallerByHashFunc = func(ctx context.Context, sha256, url string) (map[uint][]*fleet.ExistingSoftwareInstaller, error) {
		t.Errorf("GetTeamsWithInstallerByHash must not be called for dry-run with empty packages")
		return nil, nil
	}

	_, err := fleetctltest.RunAppNoChecks([]string{
		"gitops", "--dry-run",
		"-f", "../../fleetctl/testdata/gitops/team_software_installer_valid_empty_packages.yml",
	})
	require.NoError(t, err)
}

// gitops must print one message per software package the batch set will delete
// (real run) or would delete (dry run): packages on the server whose title
// matches no entry in the YAML. See #43729.
func TestGitOpsSoftwareDeletionWarnings(t *testing.T) {
	ds, _, savedTeams := testing_utils.SetupFullGitOpsPremiumServer(t)

	// Pre-populate the team: with an existing team the empty-packages dry run
	// must NOT short-circuit when installers are pending deletion.
	tmName := os.Getenv("TEST_TEAM_NAME")
	team := &fleet.Team{ID: 123, Name: tmName}
	savedTeams[tmName] = &team

	var pendingDeletion []fleet.DeletedSoftwarePackage
	ds.GetSoftwareInstallersPendingDeletionFunc = func(ctx context.Context, tmID *uint, incoming []fleet.SoftwareTitleIdentifier) ([]fleet.DeletedSoftwarePackage, error) {
		// assert (not require): this runs on a server goroutine, where FailNow would misbehave.
		assert.Empty(t, incoming) // the YAML has no packages
		return pendingDeletion, nil
	}

	file := "../../fleetctl/testdata/gitops/team_software_installer_valid_empty_packages.yml"

	t.Run("dry run reports would-be deletions", func(t *testing.T) {
		pendingDeletion = []fleet.DeletedSoftwarePackage{
			{TeamID: &team.ID, TitleID: 1, DisplayName: "Cool App"},
			{TeamID: &team.ID, TitleID: 2, DisplayName: "Teammate Tool"},
		}
		out, err := fleetctltest.RunAppNoChecks([]string{"gitops", "--dry-run", "-f", file})
		require.NoError(t, err)
		require.Contains(t, out.String(), "[-] would've deleted software - Cool App\n")
		require.Contains(t, out.String(), "[-] would've deleted software - Teammate Tool\n")
	})

	t.Run("real run reports deletions", func(t *testing.T) {
		pendingDeletion = []fleet.DeletedSoftwarePackage{
			{TeamID: &team.ID, TitleID: 1, DisplayName: "Cool App"},
		}
		out, err := fleetctltest.RunAppNoChecks([]string{"gitops", "-f", file})
		require.NoError(t, err)
		require.Contains(t, out.String(), "[-] deleted software - Cool App\n")
	})

	t.Run("no deletions, no noise", func(t *testing.T) {
		pendingDeletion = nil
		out, err := fleetctltest.RunAppNoChecks([]string{"gitops", "--dry-run", "-f", file})
		require.NoError(t, err)
		require.NotContains(t, out.String(), "deleted software")
		out, err = fleetctltest.RunAppNoChecks([]string{"gitops", "-f", file})
		require.NoError(t, err)
		require.NotContains(t, out.String(), "deleted software")
	})
}

func TestGitOpsNoTeamVPPPolicies(t *testing.T) {
	testing_utils.StartAndServeVPPServer(t)

	cases := []struct {
		noTeamFile string
		wantErr    string
		vppApps    []fleet.VPPAppResponse
	}{
		{
			noTeamFile: "testdata/gitops/subdir/no_team_vpp_policies_valid.yml",
			vppApps: []fleet.VPPAppResponse{
				{ // for more test coverage
					Platform: fleet.MacOSPlatform,
				},
				{ // for more test coverage
					TitleID:  ptr.Uint(122),
					Platform: fleet.MacOSPlatform,
				},
				{
					TeamID:     ptr.Uint(0),
					TitleID:    ptr.Uint(123),
					AppStoreID: "1",
					Platform:   fleet.IOSPlatform,
				},
				{
					TeamID:     ptr.Uint(0),
					TitleID:    ptr.Uint(124),
					AppStoreID: "1",
					Platform:   fleet.MacOSPlatform,
				},
				{
					TeamID:     ptr.Uint(0),
					TitleID:    ptr.Uint(125),
					AppStoreID: "1",
					Platform:   fleet.IPadOSPlatform,
				},
			},
		},
	}
	for _, c := range cases {
		c.noTeamFile = filepath.Join("../../fleetctl", c.noTeamFile)
		t.Run(filepath.Base(c.noTeamFile), func(t *testing.T) {
			ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
			tokExpire := time.Now().Add(time.Hour)
			token, err := test.CreateVPPTokenEncoded(tokExpire, "fleet", "ca")
			require.NoError(t, err)

			ds.SetTeamVPPAppsFunc = func(ctx context.Context, teamID *uint, adamIDs []fleet.VPPAppTeam, _ map[string]uint) (bool, error) {
				return false, nil
			}
			ds.BatchInsertVPPAppsFunc = func(ctx context.Context, apps []*fleet.VPPApp) error {
				return nil
			}
			ds.GetVPPAppsFunc = func(ctx context.Context, teamID *uint) ([]fleet.VPPAppResponse, error) {
				return c.vppApps, nil
			}
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
				return []*fleet.VPPTokenDB{{
					ID:          1,
					OrgName:     "Fleet",
					Location:    "Earth",
					RenewDate:   tokExpire,
					Token:       string(token),
					Teams:       []fleet.TeamTuple{},
					CountryCode: "us",
				}}, nil
			}
			labelToIDs := map[string]uint{
				fleet.BuiltinLabelMacOS14Plus: 1,
				"a":                           2,
				"b":                           3,
			}
			ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
				// for this test, recognize labels a and b (as well as the built-in macos 14+ one)
				ret := make(map[string]uint)
				for _, lbl := range names {
					id, ok := labelToIDs[lbl]
					if ok {
						ret[lbl] = id
					}
				}
				return ret, nil
			}
			ds.LabelsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]*fleet.Label, error) {
				return map[string]*fleet.Label{
					"a": {
						ID:   1,
						Name: "a",
					},
					"b": {
						ID:   2,
						Name: "b",
					},
				}, nil
			}
			ds.SetAsideLabelsFunc = func(ctx context.Context, notOnTeamID *uint, labels []fleet.LabelToMove, user fleet.User) error {
				return nil
			}
			ds.GetSoftwareCategoryNameToIDMapFunc = func(ctx context.Context, teamID uint, names []string) (map[string]uint, error) {
				return map[string]uint{}, nil
			}
			ds.InsertOrReplaceMDMConfigAssetFunc = func(ctx context.Context, asset fleet.MDMConfigAsset) error {
				return nil
			}
			ds.HardDeleteMDMConfigAssetFunc = func(ctx context.Context, assetName fleet.MDMAssetName) error {
				return nil
			}
			ds.TeamLiteFunc = func(ctx context.Context, id uint) (*fleet.TeamLite, error) {
				return &fleet.TeamLite{}, nil
			}

			t.Setenv("APPLE_BM_DEFAULT_TEAM", "")
			globalFile := "../../fleetctl/testdata/gitops/global_config_no_paths.yml"
			dstPath := filepath.Join(filepath.Dir(c.noTeamFile), "unassigned.yml")
			t.Cleanup(func() {
				os.Remove(dstPath)
			})
			err = file.Copy(c.noTeamFile, dstPath, 0o755)
			require.NoError(t, err)
			_, err = fleetctltest.RunAppNoChecks([]string{"gitops", "-f", globalFile, "-f", dstPath})
			if c.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, c.wantErr)
			}
		})
	}
}

func TestGitOpsNoTeamSoftwareInstallers(t *testing.T) {
	dev_mode.SetOverride("FLEET_DEV_BATCH_RETRY_INTERVAL", "1ms", t)
	testing_utils.StartSoftwareInstallerServer(t)
	testing_utils.StartAndServeVPPServer(t)

	cases := []struct {
		noTeamFile string
		wantErr    string
	}{
		{"testdata/gitops/no_team_software_installer_not_found.yml", "Please make sure that URLs are reachable from your Fleet server."},
		{"testdata/gitops/no_team_software_installer_unsupported.yml", "The file's content doesn't match a supported installer format. Supported types: .pkg, .msi, .exe, .zip, .deb, .rpm, .tar.gz, .sh, .py, .ipa or .ps1."},
		{"testdata/gitops/no_team_software_installer_too_large.yml", "The maximum file size is 513MiB"},
		{"testdata/gitops/no_team_software_installer_valid.yml", ""},
		{"testdata/gitops/no_team_software_installer_subdir.yml", ""},
		{"testdata/gitops/subdir/no_team_software_installer_valid.yml", ""},
		{"testdata/gitops/no_team_software_installer_pre_condition_multiple_queries.yml", "should have only one query."},
		{"testdata/gitops/no_team_software_installer_pre_condition_not_found.yml", "no such file or directory"},
		{"testdata/gitops/no_team_software_installer_install_not_found.yml", "no such file or directory"},
		{"testdata/gitops/no_team_software_installer_uninstall_not_found.yml", "no such file or directory"},
		{"testdata/gitops/no_team_software_installer_post_install_not_found.yml", "no such file or directory"},
		{"testdata/gitops/no_team_software_installer_no_url.yml", "at least one of hash_sha256 or url is required for each software package"},
		{
			"testdata/gitops/no_team_software_installer_invalid_self_service_value.yml",
			"Couldn't edit \"../../fleetctl/testdata/gitops/unassigned.yml\" at \"software.packages.0.self_service\", expected type bool but got string",
		},
		{
			"testdata/gitops/no_team_software_installer_invalid_both_include_exclude.yml",
			`only one of "labels_include_all", "labels_exclude_any" or "labels_include_any" can be specified`,
		},
		{"testdata/gitops/no_team_software_installer_valid_include.yml", ""},
		{"testdata/gitops/no_team_software_installer_valid_exclude.yml", ""},
		{"testdata/gitops/no_team_software_installer_valid_include_all.yml", ""},
		{
			"testdata/gitops/no_team_software_installer_invalid_unknown_label.yml",
			"Please create the missing labels, or update your settings to not refer to these labels.",
		},
		// No team tests for setup experience software/script
		{"testdata/gitops/no_team_setup_software_valid.yml", ""},
		{"testdata/gitops/no_team_setup_software_invalid_script.yml", "no_such_script.sh: no such file"},
		{"testdata/gitops/no_team_setup_software_invalid_software_package.yml", "no_such_software.yml\" does not exist for that fleet"},
		{"testdata/gitops/no_team_setup_software_invalid_vpp_app.yml", "\"no_such_app\" does not exist for that fleet"},
		{"testdata/gitops/no_team_software_installer_valid_ipa.yml", ""},
		{"testdata/gitops/no_team_software_installer_subdir_ipa.yml", ""},
	}
	for _, c := range cases {
		c.noTeamFile = filepath.Join("../../fleetctl", c.noTeamFile)
		t.Run(filepath.Base(c.noTeamFile), func(t *testing.T) {
			ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
			tokExpire := time.Now().Add(time.Hour)
			token, err := test.CreateVPPTokenEncoded(tokExpire, "fleet", "ca")
			require.NoError(t, err)

			ds.SetTeamVPPAppsFunc = func(ctx context.Context, teamID *uint, adamIDs []fleet.VPPAppTeam, _ map[string]uint) (bool, error) {
				return false, nil
			}
			ds.BatchInsertVPPAppsFunc = func(ctx context.Context, apps []*fleet.VPPApp) error {
				return nil
			}
			ds.GetVPPAppsFunc = func(ctx context.Context, teamID *uint) ([]fleet.VPPAppResponse, error) {
				return []fleet.VPPAppResponse{}, nil
			}
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
				return []*fleet.VPPTokenDB{{
					ID:          1,
					OrgName:     "Fleet",
					Location:    "Earth",
					RenewDate:   tokExpire,
					Token:       string(token),
					Teams:       []fleet.TeamTuple{},
					CountryCode: "us",
				}}, nil
			}
			ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
				return []*fleet.LabelSpec{
					{
						Name:                "a",
						Description:         "A global label",
						LabelMembershipType: fleet.LabelMembershipTypeManual,
						Hosts:               []string{"host2", "host3"},
					},
					{
						Name:                "b",
						Description:         "Another label",
						LabelMembershipType: fleet.LabelMembershipTypeDynamic,
						Query:               "SELECT 1 from osquery_info",
					},
				}, nil
			}
			ds.SetAsideLabelsFunc = func(ctx context.Context, notOnTeamID *uint, labels []fleet.LabelToMove, user fleet.User) error {
				return nil
			}
			labelToIDs := map[string]uint{
				fleet.BuiltinLabelMacOS14Plus: 1,
				"a":                           2,
				"b":                           3,
			}
			ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
				// for this test, recognize labels a and b (as well as the built-in macos 14+ one)
				ret := make(map[string]uint)
				for _, lbl := range names {
					id, ok := labelToIDs[lbl]
					if ok {
						ret[lbl] = id
					}
				}
				return ret, nil
			}
			ds.GetTeamsWithInstallerByHashFunc = func(ctx context.Context, sha256, url string) (map[uint][]*fleet.ExistingSoftwareInstaller, error) {
				return map[uint][]*fleet.ExistingSoftwareInstaller{}, nil
			}
			ds.GetInstallerByTeamAndURLFunc = func(ctx context.Context, teamID *uint, url string) (*fleet.ExistingSoftwareInstaller, error) {
				return nil, nil
			}
			ds.GetSoftwareCategoryNameToIDMapFunc = func(ctx context.Context, teamID uint, names []string) (map[string]uint, error) {
				return map[string]uint{}, nil
			}
			ds.InsertOrReplaceMDMConfigAssetFunc = func(ctx context.Context, asset fleet.MDMConfigAsset) error {
				return nil
			}
			ds.HardDeleteMDMConfigAssetFunc = func(ctx context.Context, assetName fleet.MDMAssetName) error {
				return nil
			}
			ds.TeamLiteFunc = func(ctx context.Context, id uint) (*fleet.TeamLite, error) {
				return &fleet.TeamLite{}, nil
			}

			t.Setenv("APPLE_BM_DEFAULT_TEAM", "")
			globalFile := "../../fleetctl/testdata/gitops/global_config_no_paths.yml"
			if strings.HasPrefix(filepath.Base(c.noTeamFile), "no_team_setup_software") {
				// the controls section is in the no-team test file, so use a global file without that section
				globalFile = "../../fleetctl/testdata/gitops/global_config_no_paths_no_controls.yml"
			}
			dstPath := filepath.Join(filepath.Dir(c.noTeamFile), "unassigned.yml")
			t.Cleanup(func() {
				os.Remove(dstPath)
			})
			err = file.Copy(c.noTeamFile, dstPath, 0o755)
			require.NoError(t, err)
			_, err = fleetctltest.RunAppNoChecks([]string{"gitops", "-f", globalFile, "-f", dstPath})
			if c.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, c.wantErr)
			}
		})
	}
}

func TestGitOpsTeamVPPApps(t *testing.T) {
	testing_utils.StartAndServeVPPServer(t)

	cases := []struct {
		file            string
		wantErr         string
		tokenExpiration time.Time
		expectedLabels  map[string]uint
		dryRun          bool
	}{
		{"testdata/gitops/team_vpp_valid_app.yml", "", time.Now().Add(24 * time.Hour), map[string]uint{}, false},
		{"testdata/gitops/team_vpp_valid_app_self_service.yml", "", time.Now().Add(24 * time.Hour), map[string]uint{}, false},
		{"testdata/gitops/team_vpp_valid_empty.yml", "", time.Now().Add(24 * time.Hour), map[string]uint{}, false},
		{"testdata/gitops/team_vpp_valid_empty.yml", "", time.Now().Add(-24 * time.Hour), map[string]uint{}, false},
		{"testdata/gitops/team_vpp_valid_app.yml", `VPP token "Earth" is expired. Please renew it and try again.`, time.Now().Add(-24 * time.Hour), map[string]uint{}, false},
		{"testdata/gitops/team_vpp_invalid_app.yml", `isn't available in the "Earth" VPP token`, time.Now().Add(24 * time.Hour), map[string]uint{}, false},
		{
			"testdata/gitops/team_vpp_incorrect_type.yml", "Couldn't edit \"../../fleetctl/testdata/gitops/team_vpp_incorrect_type.yml\" at \"software.app_store_apps.0.app_store_id\", expected type string but got number",
			time.Now().Add(24 * time.Hour),
			map[string]uint{},
			false,
		},
		{"testdata/gitops/team_vpp_empty_adamid.yml", "software app store id required", time.Now().Add(24 * time.Hour), map[string]uint{}, false},
		{
			"testdata/gitops/team_vpp_valid_app_labels_exclude_any.yml", "", time.Now().Add(24 * time.Hour),
			map[string]uint{"label 1": 1, "label 2": 2},
			false,
		},
		{
			"testdata/gitops/team_vpp_valid_app_labels_include_any.yml", "", time.Now().Add(24 * time.Hour),
			map[string]uint{"label 1": 1, "label 2": 2},
			false,
		},
		{
			"testdata/gitops/team_vpp_valid_app_labels_include_all.yml", "", time.Now().Add(24 * time.Hour),
			map[string]uint{"label 1": 1, "label 2": 2},
			false,
		},
		{
			"testdata/gitops/team_vpp_invalid_app_labels_exclude_any.yml",
			"Please create the missing labels, or update your settings to not refer to these labels.", time.Now().Add(24 * time.Hour),
			map[string]uint{"label 1": 1, "label 2": 2},
			false,
		},
		{
			"testdata/gitops/team_vpp_invalid_app_labels_include_any.yml",
			"Please create the missing labels, or update your settings to not refer to these labels.", time.Now().Add(24 * time.Hour),
			map[string]uint{"label 1": 1, "label 2": 2},
			false,
		},
		{
			"testdata/gitops/team_vpp_invalid_app_labels_both.yml",
			`only one of "labels_include_all", "labels_exclude_any" or "labels_include_any" can be specified for app store app`, time.Now().Add(24 * time.Hour),
			map[string]uint{},
			false,
		},
		// The dry run must report an unavailable app the same way the real apply
		// does, including for a team that does not exist yet.
		{"testdata/gitops/team_vpp_invalid_app.yml", `Couldn't apply. App "999999999" isn't available in any VPP token. Please purchase a license in Apple Business and try again.`, time.Now().Add(24 * time.Hour), map[string]uint{}, true},
		{"testdata/gitops/team_vpp_valid_app.yml", "", time.Now().Add(24 * time.Hour), map[string]uint{}, true},
	}

	for _, c := range cases {
		c.file = filepath.Join("../../fleetctl", c.file)
		name := filepath.Base(c.file)
		if c.dryRun {
			name += " (dry run)"
		}
		t.Run(name, func(t *testing.T) {
			ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
			token, err := test.CreateVPPTokenEncoded(c.tokenExpiration, "fleet", "ca")
			require.NoError(t, err)

			ds.SetTeamVPPAppsFunc = func(ctx context.Context, teamID *uint, adamIDs []fleet.VPPAppTeam, _ map[string]uint) (bool, error) {
				return false, nil
			}
			ds.BatchInsertVPPAppsFunc = func(ctx context.Context, apps []*fleet.VPPApp) error {
				return nil
			}
			ds.GetVPPAppsFunc = func(ctx context.Context, teamID *uint) ([]fleet.VPPAppResponse, error) {
				return []fleet.VPPAppResponse{}, nil
			}

			// On a dry run the team does not exist yet, so the server validates
			// App Store apps against every token instead of the team's own.
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
				return []*fleet.VPPTokenDB{{
					ID:          1,
					OrgName:     "Fleet",
					Location:    "Earth",
					RenewDate:   c.tokenExpiration,
					Token:       string(token),
					Teams:       []fleet.TeamTuple{},
					CountryCode: "us",
				}}, nil
			}

			ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
				return []*fleet.LabelSpec{
					{
						Name:                "label 1",
						Description:         "A global label",
						LabelMembershipType: fleet.LabelMembershipTypeManual,
						Hosts:               []string{"host2", "host3"},
					},
					{
						Name:                "label 2",
						Description:         "Another label",
						LabelMembershipType: fleet.LabelMembershipTypeDynamic,
						Query:               "SELECT 1 from osquery_info",
					},
				}, nil
			}
			ds.GetSoftwareCategoryNameToIDMapFunc = func(ctx context.Context, teamID uint, names []string) (map[string]uint, error) {
				return map[string]uint{}, nil
			}

			found := make(map[string]uint)
			ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
				for _, l := range names {
					if id, ok := c.expectedLabels[l]; ok {
						found[l] = id
					}
				}
				return found, nil
			}
			ds.LabelsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]*fleet.Label, error) {
				found2 := make(map[string]*fleet.Label)
				for _, l := range names {
					if id, ok := c.expectedLabels[l]; ok {
						found2[l] = &fleet.Label{
							ID:   id,
							Name: l,
						}
					}
				}
				return found2, nil
			}
			ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
				return []*fleet.CertificateTemplateResponseSummary{}, &fleet.PaginationMetadata{}, nil
			}

			ds.ListCertificateAuthoritiesFunc = func(ctx context.Context) ([]*fleet.CertificateAuthoritySummary, error) {
				return nil, nil
			}
			ds.InsertOrReplaceMDMConfigAssetFunc = func(ctx context.Context, asset fleet.MDMConfigAsset) error {
				return nil
			}
			ds.HardDeleteMDMConfigAssetFunc = func(ctx context.Context, assetName fleet.MDMAssetName) error {
				return nil
			}

			args := []string{"gitops", "-f", c.file}
			if c.dryRun {
				args = append(args, "--dry-run")
			}
			_, err = fleetctltest.RunAppNoChecks(args)

			if c.wantErr == "" {
				require.NoError(t, err)
				if len(c.expectedLabels) > 0 {
					require.True(t, ds.LabelIDsByNameFuncInvoked)
					require.True(t, ds.LabelsByNameFuncInvoked)
				}

				require.Equal(t, c.expectedLabels, found)
			} else {
				require.ErrorContains(t, err, c.wantErr)
			}
		})
	}
}

// TestGitOpsAppStoreAppLocation applies App Store apps bound to different VPP
// tokens of one fleet, then round-trips them through generate-gitops.
func (s *enterpriseIntegrationGitopsTestSuite) TestGitOpsAppStoreAppLocation() {
	t := s.T()
	ctx := t.Context()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)
	admin := fleet.User{
		Name:       "Admin " + uuid.NewString(),
		Email:      uuid.NewString() + "@example.com",
		GlobalRole: new(fleet.RoleAdmin),
	}
	require.NoError(t, admin.SetPassword(test.GoodPassword, 10, 10))
	_, err := s.DS.NewUser(ctx, &admin)
	require.NoError(t, err)
	adminConfig := s.createFleetctlConfig(t, admin)

	assetsByBearer := map[string][]vpp.Asset{}
	testing_utils.StartAndServeVPPServerWithAssets(t, assetsByBearer)

	teamName := uuid.NewString()
	team, err := s.DS.NewTeam(ctx, &fleet.Team{Name: teamName})
	require.NoError(t, err)

	addToken := func(location string, adamIDs ...string) uint {
		data, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Acme", location)
		require.NoError(t, err)
		inserted, err := s.DS.InsertVPPToken(ctx, data)
		require.NoError(t, err)
		_, err = s.DS.UpdateVPPTokenTeams(ctx, inserted.ID, []uint{team.ID})
		require.NoError(t, err)
		tok, err := s.DS.GetVPPToken(ctx, inserted.ID)
		require.NoError(t, err)
		var assets []vpp.Asset
		for _, id := range adamIDs {
			assets = append(assets, vpp.Asset{AdamID: id, PricingParam: "STDQ", AvailableCount: 5})
		}
		assetsByBearer[tok.Token] = assets
		return tok.ID
	}
	usID := addToken("Acme US", "1", "2")
	jpID := addToken("Acme Japan", "3")

	teamFile := filepath.Join(t.TempDir(), "team.yml")
	apply := func(file string) {
		require.Contains(t, fleetctltest.RunAppForTest(t, []string{
			"gitops", "--config", fleetctlConfig.Name(), "-f", file,
		}), "gitops succeeded")
	}
	applyApps := func(apps string) {
		require.NoError(t, os.WriteFile(teamFile, fmt.Appendf(nil, `
controls:
software:
  app_store_apps:
%s
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
reports:
`, apps, teamName), 0o644))
		apply(teamFile)
	}

	type applied struct {
		ID         uint   `db:"id"`
		AdamID     string `db:"adam_id"`
		Platform   string `db:"platform"`
		VPPTokenID uint   `db:"vpp_token_id"`
	}
	assigned := func() []applied {
		var out []applied
		mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &out,
				`SELECT id, adam_id, platform, vpp_token_id FROM vpp_apps_teams
				 WHERE global_or_team_id = ? ORDER BY adam_id, platform`, team.ID)
		})
		return out
	}
	// requireTokens asserts every row of an app is on the given token.
	requireTokens := func(rows []applied, want map[string]uint) {
		got := map[string]uint{}
		for _, r := range rows {
			if prev, ok := got[r.AdamID]; ok {
				require.Equal(t, prev, r.VPPTokenID, "app %s rows split across tokens", r.AdamID)
			}
			got[r.AdamID] = r.VPPTokenID
		}
		require.Equal(t, want, got)
	}

	const withLocation = `    - app_store_id: "1"
    - app_store_id: "3"
      platform: ipados
      location: Acme Japan`

	// App 1 has no location and binds to the first-added token, app 3 binds to the named one.
	applyApps(withLocation)
	first := assigned()
	require.NotEmpty(t, first)
	requireTokens(first, map[string]uint{"1": usID, "3": jpID})

	// Re-running the same YAML changes nothing.
	applyApps(withLocation)
	require.Equal(t, first, assigned())

	// generate-gitops writes each app's token location, and the output re-applies cleanly.
	genDir := t.TempDir()
	_, err = fleetctltest.RunAppNoChecks([]string{"generate-gitops", "--config", adminConfig.Name(), "--fleet", teamName, "--dir", genDir, "--insecure"})
	require.NoError(t, err)
	genTeamFiles, err := filepath.Glob(filepath.Join(genDir, "fleets", "*.yml"))
	require.NoError(t, err)
	require.Len(t, genTeamFiles, 1)
	raw, err := os.ReadFile(genTeamFiles[0]) //nolint:gosec // reading a generated file under t.TempDir()
	require.NoError(t, err)
	var generated struct {
		Software struct {
			AppStoreApps []struct {
				AppStoreID string `json:"app_store_id"`
				Location   string `json:"location"`
			} `json:"app_store_apps"`
		} `json:"software"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &generated))
	locations := map[string]string{}
	for _, app := range generated.Software.AppStoreApps {
		locations[app.AppStoreID] = app.Location
	}
	require.Equal(t, map[string]string{"1": "Acme US", "3": "Acme Japan"}, locations, string(raw))

	require.Contains(t, fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(), "--dry-run", "-f", genTeamFiles[0],
	}), "gitops dry run succeeded")
	apply(genTeamFiles[0])
	require.Equal(t, first, assigned())

	// A third token on the fleet leaves both apps where they were.
	addToken("Acme EU", "1", "2")
	applyApps(withLocation)
	require.Equal(t, first, assigned())

	// An existing app without location stays on its token.
	applyApps(`    - app_store_id: "1"
    - app_store_id: "3"
      platform: ipados`)
	require.Equal(t, first, assigned())
}

// TestGitOpsTeamVPPAndApp tests the flow where a new team is created with VPP apps.
// GitOps must first create the team, then assign VPP token to it, and only then add VPP apps.
func TestGitOpsTeamVPPAndApp(t *testing.T) {
	testing_utils.StartAndServeVPPServer(t)
	ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
	renewDate := time.Now().Add(24 * time.Hour)
	token, err := test.CreateVPPTokenEncoded(renewDate, "fleet", "ca")
	require.NoError(t, err)

	ds.GetVPPAppsFunc = func(ctx context.Context, teamID *uint) ([]fleet.VPPAppResponse, error) {
		return []fleet.VPPAppResponse{}, nil
	}
	ds.GetABMTokenCountFunc = func(ctx context.Context) (int, error) {
		return 0, nil
	}

	ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
		return []*fleet.CertificateTemplateResponseSummary{}, &fleet.PaginationMetadata{}, nil
	}

	ds.ListCertificateAuthoritiesFunc = func(ctx context.Context) ([]*fleet.CertificateAuthoritySummary, error) {
		return nil, nil
	}

	// The following mocks are key to this test.
	vppToken := &fleet.VPPTokenDB{
		ID:          1,
		OrgName:     "Fleet",
		Location:    "Earth",
		RenewDate:   renewDate,
		Token:       string(token),
		Teams:       nil,
		CountryCode: "us",
	}
	tokensByTeams := make(map[uint]*fleet.VPPTokenDB)
	ds.UpdateVPPTokenTeamsFunc = func(ctx context.Context, id uint, teams []uint) (*fleet.VPPTokenDB, error) {
		for _, teamID := range teams {
			tokensByTeams[teamID] = vppToken
		}
		return vppToken, nil
	}
	// The server mutates the tokens it lists, and assignment decides which
	// fleets a token serves, so list a copy that reflects tokensByTeams.
	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
		tok := *vppToken
		tok.Teams = nil
		for teamID := range tokensByTeams {
			tok.Teams = append(tok.Teams, fleet.TeamTuple{ID: teamID})
		}
		return []*fleet.VPPTokenDB{&tok}, nil
	}
	ds.GetSoftwareCategoryNameToIDMapFunc = func(ctx context.Context, teamID uint, names []string) (map[string]uint, error) {
		return map[string]uint{}, nil
	}
	ds.InsertOrReplaceMDMConfigAssetFunc = func(ctx context.Context, asset fleet.MDMConfigAsset) error {
		return nil
	}
	ds.HardDeleteMDMConfigAssetFunc = func(ctx context.Context, assetName fleet.MDMAssetName) error {
		return nil
	}
	ds.TeamLiteFunc = func(ctx context.Context, id uint) (*fleet.TeamLite, error) {
		return &fleet.TeamLite{}, nil
	}

	buf, err := fleetctltest.RunAppNoChecks([]string{
		"gitops", "-f", "../../fleetctl/testdata/gitops/global_config_vpp.yml", "-f",
		"../../fleetctl/testdata/gitops/team_vpp_valid_app.yml",
	})
	require.NoError(t, err)
	assert.True(t, ds.UpdateVPPTokenTeamsFuncInvoked)
	assert.True(t, ds.ListVPPTokensFuncInvoked)
	assert.True(t, ds.SetTeamVPPAppsFuncInvoked)
	assert.Contains(t, buf.String(), fmt.Sprintf(fleetctl.ReapplyingTeamForVPPAppsMsg, teamName))
}

// TestGitOpsExistingTeamVPPAppsWithMissingTeam tests the scenario where:
// - An existing team with app_store_apps is in the VPP config
// - A NEW team (doesn't exist yet) is also in the VPP config
// When there are missing VPP teams, the VPP config is temporarily cleared,
// which removes VPP assignments for ALL teams. We must defer app_store_apps
// for all VPP teams, not just missing ones. (Issue #40785)
func TestGitOpsExistingTeamVPPAppsWithMissingTeam(t *testing.T) {
	testing_utils.StartAndServeVPPServer(t)
	ds, _, savedTeams := testing_utils.SetupFullGitOpsPremiumServer(t)
	renewDate := time.Now().Add(24 * time.Hour)
	token, err := test.CreateVPPTokenEncoded(renewDate, "fleet", "ca")
	require.NoError(t, err)

	existingTeamName := "Existing Team"
	newTeamName := "New Team"

	// Pre-populate the existing team so checkVPPTeamAssignments sees it.
	existingTeam := &fleet.Team{ID: 42, Name: existingTeamName}
	savedTeams[existingTeamName] = &existingTeam

	// No existing labels — this test doesn't test label behavior.
	ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
		return nil, nil
	}

	ds.GetVPPAppsFunc = func(ctx context.Context, teamID *uint) ([]fleet.VPPAppResponse, error) {
		return []fleet.VPPAppResponse{}, nil
	}
	ds.GetABMTokenCountFunc = func(ctx context.Context) (int, error) {
		return 0, nil
	}
	ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
		return []*fleet.CertificateTemplateResponseSummary{}, &fleet.PaginationMetadata{}, nil
	}
	ds.ListCertificateAuthoritiesFunc = func(ctx context.Context) ([]*fleet.CertificateAuthoritySummary, error) {
		return nil, nil
	}

	vppToken := &fleet.VPPTokenDB{
		ID:          1,
		OrgName:     "Fleet",
		Location:    "Earth",
		RenewDate:   renewDate,
		Token:       string(token),
		Teams:       nil,
		CountryCode: "us",
	}
	tokensByTeams := make(map[uint]*fleet.VPPTokenDB)
	ds.UpdateVPPTokenTeamsFunc = func(ctx context.Context, id uint, teams []uint) (*fleet.VPPTokenDB, error) {
		for _, teamID := range teams {
			tokensByTeams[teamID] = vppToken
		}
		return vppToken, nil
	}
	// The server mutates the tokens it lists, and assignment decides which
	// fleets a token serves, so list a copy that reflects tokensByTeams.
	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
		tok := *vppToken
		tok.Teams = nil
		for teamID := range tokensByTeams {
			tok.Teams = append(tok.Teams, fleet.TeamTuple{ID: teamID})
		}
		return []*fleet.VPPTokenDB{&tok}, nil
	}
	ds.GetSoftwareCategoryNameToIDMapFunc = func(ctx context.Context, teamID uint, names []string) (map[string]uint, error) {
		return map[string]uint{}, nil
	}
	ds.InsertOrReplaceMDMConfigAssetFunc = func(ctx context.Context, asset fleet.MDMConfigAsset) error {
		return nil
	}
	ds.HardDeleteMDMConfigAssetFunc = func(ctx context.Context, assetName fleet.MDMAssetName) error {
		return nil
	}
	ds.TeamLiteFunc = func(ctx context.Context, id uint) (*fleet.TeamLite, error) {
		return &fleet.TeamLite{}, nil
	}

	globalCfg := fmt.Sprintf(`
policies:
queries:
agent_options:
controls:
org_settings:
  mdm:
    volume_purchasing_program:
      - location: Earth
        fleets:
          - %q
          - %q
  server_settings:
    server_url: https://example.com
  org_info:
    org_name: Fleet
  secrets:
    - secret: "FLEET_GLOBAL_ENROLL_SECRET"
`, existingTeamName, newTeamName)

	teamCfg := func(name string) string {
		return fmt.Sprintf(`
name: %q
settings:
  secrets:
    - secret: "%s-secret"
  features:
    enable_host_users: true
    enable_software_inventory: true
  host_expiry_settings:
    host_expiry_enabled: true
    host_expiry_window: 30
agent_options:
controls:
policies:
queries:
software:
  app_store_apps:
    - app_store_id: "1"
`, name, name)
	}

	tmpDir := t.TempDir()
	globalFile := filepath.Join(tmpDir, "default.yml")
	require.NoError(t, os.WriteFile(globalFile, []byte(globalCfg), 0o644))
	existingTeamFile := filepath.Join(tmpDir, "existing-team.yml")
	require.NoError(t, os.WriteFile(existingTeamFile, []byte(teamCfg(existingTeamName)), 0o644))
	newTeamFile := filepath.Join(tmpDir, "new-team.yml")
	require.NoError(t, os.WriteFile(newTeamFile, []byte(teamCfg(newTeamName)), 0o644))

	buf, err := fleetctltest.RunAppNoChecks([]string{
		"gitops", "-f", globalFile, "-f", existingTeamFile, "-f", newTeamFile,
	})
	require.NoError(t, err)
	assert.True(t, ds.UpdateVPPTokenTeamsFuncInvoked)
	assert.True(t, ds.ListVPPTokensFuncInvoked)
	assert.True(t, ds.SetTeamVPPAppsFuncInvoked)
	// Both teams should have had their VPP apps deferred and re-applied.
	assert.Contains(t, buf.String(), fmt.Sprintf(fleetctl.ReapplyingTeamForVPPAppsMsg, existingTeamName))
	assert.Contains(t, buf.String(), fmt.Sprintf(fleetctl.ReapplyingTeamForVPPAppsMsg, newTeamName))
}

// TestGitOpsVPPMissingTeamKeepsExistingAssignments covers issue #51687: when the VPP
// config references a team that doesn't exist yet, the interim config applied before
// teams are created must keep every assignment to an existing team. Previously the
// whole VPP section was held back, which the server received as an empty list and
// answered by clearing ALL token/team assignments — a run that failed before the
// end-of-run re-apply (e.g. on an unrelated error) left them wiped permanently.
func TestGitOpsVPPMissingTeamKeepsExistingAssignments(t *testing.T) {
	testing_utils.StartAndServeVPPServer(t)
	ds, _, savedTeams := testing_utils.SetupFullGitOpsPremiumServer(t)
	renewDate := time.Now().Add(24 * time.Hour)
	token, err := test.CreateVPPTokenEncoded(renewDate, "fleet", "ca")
	require.NoError(t, err)

	existingTeamName := "Existing Team"
	newTeamName := "New Team"

	existingTeam := &fleet.Team{ID: 42, Name: existingTeamName}
	savedTeams[existingTeamName] = &existingTeam

	ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
		return nil, nil
	}
	ds.GetVPPAppsFunc = func(ctx context.Context, teamID *uint) ([]fleet.VPPAppResponse, error) {
		return []fleet.VPPAppResponse{}, nil
	}
	ds.GetABMTokenCountFunc = func(ctx context.Context) (int, error) {
		return 0, nil
	}
	ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
		return []*fleet.CertificateTemplateResponseSummary{}, &fleet.PaginationMetadata{}, nil
	}
	ds.ListCertificateAuthoritiesFunc = func(ctx context.Context) ([]*fleet.CertificateAuthoritySummary, error) {
		return nil, nil
	}

	// The token is already assigned to the existing team before the run.
	vppToken := &fleet.VPPTokenDB{
		ID:          1,
		OrgName:     "Fleet",
		Location:    "Earth",
		RenewDate:   renewDate,
		Token:       string(token),
		Teams:       []fleet.TeamTuple{{ID: existingTeam.ID, Name: existingTeamName}},
		CountryCode: "us",
	}
	tokensByTeams := map[uint]*fleet.VPPTokenDB{existingTeam.ID: vppToken}
	var updateCalls [][]uint
	ds.UpdateVPPTokenTeamsFunc = func(ctx context.Context, id uint, teams []uint) (*fleet.VPPTokenDB, error) {
		updateCalls = append(updateCalls, teams)
		for _, teamID := range teams {
			tokensByTeams[teamID] = vppToken
		}
		return vppToken, nil
	}
	// The server mutates the tokens it lists, and assignment decides which
	// fleets a token serves, so list a copy that reflects tokensByTeams.
	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
		tok := *vppToken
		tok.Teams = nil
		for teamID := range tokensByTeams {
			name := existingTeamName
			if teamID != existingTeam.ID {
				name = newTeamName
			}
			tok.Teams = append(tok.Teams, fleet.TeamTuple{ID: teamID, Name: name})
		}
		return []*fleet.VPPTokenDB{&tok}, nil
	}
	ds.GetSoftwareCategoryNameToIDMapFunc = func(ctx context.Context, teamID uint, names []string) (map[string]uint, error) {
		return map[string]uint{}, nil
	}
	ds.InsertOrReplaceMDMConfigAssetFunc = func(ctx context.Context, asset fleet.MDMConfigAsset) error {
		return nil
	}
	ds.HardDeleteMDMConfigAssetFunc = func(ctx context.Context, assetName fleet.MDMAssetName) error {
		return nil
	}
	ds.TeamLiteFunc = func(ctx context.Context, id uint) (*fleet.TeamLite, error) {
		return &fleet.TeamLite{}, nil
	}

	globalCfg := fmt.Sprintf(`
policies:
queries:
agent_options:
controls:
org_settings:
  mdm:
    volume_purchasing_program:
      - location: Earth
        fleets:
          - %q
          - %q
  server_settings:
    server_url: https://example.com
  org_info:
    org_name: Fleet
  secrets:
    - secret: "FLEET_GLOBAL_ENROLL_SECRET"
`, existingTeamName, newTeamName)

	teamCfg := func(name string) string {
		return fmt.Sprintf(`
name: %q
settings:
  secrets:
    - secret: "%s-secret"
  features:
    enable_host_users: true
    enable_software_inventory: true
  host_expiry_settings:
    host_expiry_enabled: true
    host_expiry_window: 30
agent_options:
controls:
policies:
queries:
software:
`, name, name)
	}

	tmpDir := t.TempDir()
	globalFile := filepath.Join(tmpDir, "default.yml")
	require.NoError(t, os.WriteFile(globalFile, []byte(globalCfg), 0o644))
	existingTeamFile := filepath.Join(tmpDir, "existing-team.yml")
	require.NoError(t, os.WriteFile(existingTeamFile, []byte(teamCfg(existingTeamName)), 0o644))
	newTeamFile := filepath.Join(tmpDir, "new-team.yml")
	require.NoError(t, os.WriteFile(newTeamFile, []byte(teamCfg(newTeamName)), 0o644))

	_, err = fleetctltest.RunAppNoChecks([]string{
		"gitops", "-f", globalFile, "-f", existingTeamFile, "-f", newTeamFile,
	})
	require.NoError(t, err)

	// The existing team's assignment must be present in every write; a write without
	// it means the run had a window (or a permanent state, if interrupted) with the
	// assignment lost.
	require.True(t, ds.UpdateVPPTokenTeamsFuncInvoked)
	for i, call := range updateCalls {
		assert.Contains(t, call, existingTeam.ID,
			"UpdateVPPTokenTeams call %d dropped the existing team's assignment", i)
	}
}

func TestGitOpsVPPUnassignedKeepsNoTeamAssignment(t *testing.T) {
	testing_utils.StartAndServeVPPServer(t)
	ds, _, savedTeams := testing_utils.SetupFullGitOpsPremiumServer(t)
	renewDate := time.Now().Add(24 * time.Hour)
	token, err := test.CreateVPPTokenEncoded(renewDate, "fleet", "ca")
	require.NoError(t, err)

	teamName := "Workstations"
	team := &fleet.Team{ID: 42, Name: teamName}
	savedTeams[teamName] = &team

	ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
		return nil, nil
	}
	ds.GetVPPAppsFunc = func(ctx context.Context, teamID *uint) ([]fleet.VPPAppResponse, error) {
		return []fleet.VPPAppResponse{}, nil
	}
	ds.GetABMTokenCountFunc = func(ctx context.Context) (int, error) {
		return 0, nil
	}
	ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
		return []*fleet.CertificateTemplateResponseSummary{}, &fleet.PaginationMetadata{}, nil
	}
	ds.ListCertificateAuthoritiesFunc = func(ctx context.Context) ([]*fleet.CertificateAuthoritySummary, error) {
		return nil, nil
	}

	vppToken := &fleet.VPPTokenDB{
		ID:          1,
		OrgName:     "Fleet",
		Location:    "Earth",
		RenewDate:   renewDate,
		Token:       string(token),
		Teams:       []fleet.TeamTuple{{ID: 0, Name: fleet.DisplayNameNoTeam}, {ID: team.ID, Name: teamName}},
		CountryCode: "us",
	}
	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
		tok := *vppToken
		return []*fleet.VPPTokenDB{&tok}, nil
	}
	var updateCalls [][]uint
	ds.UpdateVPPTokenTeamsFunc = func(ctx context.Context, id uint, teams []uint) (*fleet.VPPTokenDB, error) {
		updateCalls = append(updateCalls, teams)
		return vppToken, nil
	}
	ds.GetSoftwareCategoryNameToIDMapFunc = func(ctx context.Context, teamID uint, names []string) (map[string]uint, error) {
		return map[string]uint{}, nil
	}
	ds.TeamLiteFunc = func(ctx context.Context, id uint) (*fleet.TeamLite, error) {
		return &fleet.TeamLite{}, nil
	}

	globalCfg := fmt.Sprintf(`
policies:
queries:
agent_options:
controls:
org_settings:
  mdm:
    volume_purchasing_program:
      - location: Earth
        fleets:
          - Unassigned
          - %q
  server_settings:
    server_url: https://example.com
  org_info:
    org_name: Fleet
  secrets:
    - secret: "FLEET_GLOBAL_ENROLL_SECRET"
`, teamName)
	teamCfg := fmt.Sprintf(`
name: %q
settings:
  secrets:
    - secret: "%s-secret"
agent_options:
controls:
policies:
queries:
software:
`, teamName, teamName)

	tmpDir := t.TempDir()
	globalFile := filepath.Join(tmpDir, "default.yml")
	require.NoError(t, os.WriteFile(globalFile, []byte(globalCfg), 0o644))
	teamFile := filepath.Join(tmpDir, "workstations.yml")
	require.NoError(t, os.WriteFile(teamFile, []byte(teamCfg), 0o644))

	_, err = fleetctltest.RunAppNoChecks([]string{"gitops", "-f", globalFile, "-f", teamFile})
	require.NoError(t, err)

	require.NotEmpty(t, updateCalls)
	for i, call := range updateCalls {
		assert.Contains(t, call, uint(0),
			"UpdateVPPTokenTeams call %d dropped No team, which deletes the token's Unassigned App Store apps", i)
		assert.ElementsMatch(t, []uint{0, team.ID}, call, "UpdateVPPTokenTeams call %d", i)
	}
}

// TestGitOpsABMMissingTeamKeepsExistingAssignments is the apple_business analog of
// TestGitOpsVPPMissingTeamKeepsExistingAssignments (issue #51687): when an ABM entry
// references a team that doesn't exist yet, the interim config must keep every
// default-fleet assignment that points at an existing team. Previously the section was
// held back, reached the server as an empty list, and cleared every token's defaults.
func TestGitOpsABMMissingTeamKeepsExistingAssignments(t *testing.T) {
	ds, _, savedTeams := testing_utils.SetupFullGitOpsPremiumServer(t)

	existingTeamName := "Existing Team"
	newTeamName := "New Team"

	existingTeam := &fleet.Team{ID: 42, Name: existingTeamName}
	savedTeams[existingTeamName] = &existingTeam

	ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
		return nil, nil
	}
	ds.GetVPPAppsFunc = func(ctx context.Context, teamID *uint) ([]fleet.VPPAppResponse, error) {
		return []fleet.VPPAppResponse{}, nil
	}
	ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
		return []*fleet.CertificateTemplateResponseSummary{}, &fleet.PaginationMetadata{}, nil
	}
	ds.ListCertificateAuthoritiesFunc = func(ctx context.Context) ([]*fleet.CertificateAuthoritySummary, error) {
		return nil, nil
	}
	ds.InsertOrReplaceMDMConfigAssetFunc = func(ctx context.Context, asset fleet.MDMConfigAsset) error {
		return nil
	}
	ds.HardDeleteMDMConfigAssetFunc = func(ctx context.Context, assetName fleet.MDMAssetName) error {
		return nil
	}
	ds.TeamLiteFunc = func(ctx context.Context, id uint) (*fleet.TeamLite, error) {
		return &fleet.TeamLite{}, nil
	}
	ds.GetABMTokenCountFunc = func(ctx context.Context) (int, error) {
		return 1, nil
	}
	// Fresh copies per call: validateABMAssignments mutates the returned tokens. Token 1
	// ("Fleet ABM") already points every platform default at the existing team before the
	// run; token 2 is the newly added one whose default fleet is created in this run.
	ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
		return []*fleet.ABMToken{
			{
				ID:                  1,
				OrganizationName:    "Fleet ABM",
				MacOSDefaultTeamID:  new(existingTeam.ID),
				IOSDefaultTeamID:    new(existingTeam.ID),
				IPadOSDefaultTeamID: new(existingTeam.ID),
				BYODDefaultTeamID:   new(existingTeam.ID),
			},
			{ID: 2, OrganizationName: "Other ABM"},
		}, nil
	}
	type abmSave struct {
		org                      string
		macos, ios, ipados, byod *uint
	}
	var saveCalls []abmSave
	ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error {
		saveCalls = append(saveCalls, abmSave{
			org:    tok.OrganizationName,
			macos:  tok.MacOSDefaultTeamID,
			ios:    tok.IOSDefaultTeamID,
			ipados: tok.IPadOSDefaultTeamID,
			byod:   tok.BYODDefaultTeamID,
		})
		return nil
	}

	// Fleet ABM keeps the existing team on every platform; Other ABM points at the
	// not-yet-created team, which is what triggers the interim strip/filter path.
	globalCfg := fmt.Sprintf(`
policies:
queries:
agent_options:
controls:
org_settings:
  mdm:
    apple_business:
      - organization_name: Fleet ABM
        macos_fleet: %q
        ios_fleet: %q
        ipados_fleet: %q
        byod_fleet: %q
      - organization_name: Other ABM
        macos_fleet: %q
  server_settings:
    server_url: https://example.com
  org_info:
    org_name: Fleet
  secrets:
    - secret: "FLEET_GLOBAL_ENROLL_SECRET"
`, existingTeamName, existingTeamName, existingTeamName, existingTeamName, newTeamName)

	teamCfg := func(name string) string {
		return fmt.Sprintf(`
name: %q
settings:
  secrets:
    - secret: "%s-secret"
  features:
    enable_host_users: true
    enable_software_inventory: true
  host_expiry_settings:
    host_expiry_enabled: true
    host_expiry_window: 30
agent_options:
controls:
policies:
queries:
software:
`, name, name)
	}

	tmpDir := t.TempDir()
	globalFile := filepath.Join(tmpDir, "default.yml")
	require.NoError(t, os.WriteFile(globalFile, []byte(globalCfg), 0o644))
	existingTeamFile := filepath.Join(tmpDir, "existing-team.yml")
	require.NoError(t, os.WriteFile(existingTeamFile, []byte(teamCfg(existingTeamName)), 0o644))
	newTeamFile := filepath.Join(tmpDir, "new-team.yml")
	require.NoError(t, os.WriteFile(newTeamFile, []byte(teamCfg(newTeamName)), 0o644))

	_, err := fleetctltest.RunAppNoChecks([]string{
		"gitops", "-f", globalFile, "-f", existingTeamFile, "-f", newTeamFile,
	})
	require.NoError(t, err)

	// Fleet ABM's defaults (all the existing team) must survive every save; a save with
	// any of them nil means the run had a window — or a permanent state, if interrupted —
	// with that platform's assignment lost.
	require.True(t, ds.SaveABMTokenFuncInvoked)
	var fleetABMSaves int
	for i, call := range saveCalls {
		if call.org != "Fleet ABM" {
			continue
		}
		fleetABMSaves++
		for _, d := range []struct {
			name string
			id   *uint
		}{{"macOS", call.macos}, {"iOS", call.ios}, {"iPadOS", call.ipados}, {"BYOD", call.byod}} {
			if assert.NotNil(t, d.id, "SaveABMToken call %d dropped Fleet ABM's %s default fleet", i, d.name) {
				assert.Equal(t, existingTeam.ID, *d.id, "SaveABMToken call %d changed Fleet ABM's %s default fleet", i, d.name)
			}
		}
	}
	require.NotZero(t, fleetABMSaves, "expected at least one SaveABMToken call for Fleet ABM")
}

// TestGitOpsNewTeamVPPSharedWithUnsuppliedExistingTeam covers issue #44444: adding
// a NEW team that shares a VPP token with an EXISTING team must succeed even when
// the existing team's config file is NOT supplied in the same run. Detecting a
// missing (new) team strips the VPP config and re-applies it after teams are
// created; that re-apply must validate referenced teams against teams that exist in
// Fleet, not only against teams whose files were supplied this run. Previously this
// errored with "volume_purchasing_program fleet <existing> not found in fleet configs".
func TestGitOpsNewTeamVPPSharedWithUnsuppliedExistingTeam(t *testing.T) {
	testing_utils.StartAndServeVPPServer(t)
	ds, _, savedTeams := testing_utils.SetupFullGitOpsPremiumServer(t)
	renewDate := time.Now().Add(24 * time.Hour)
	token, err := test.CreateVPPTokenEncoded(renewDate, "fleet", "ca")
	require.NoError(t, err)

	existingTeamName := "Existing Team"
	newTeamName := "New Team"

	// Pre-populate the existing team so it exists in Fleet, but deliberately do NOT
	// supply its config file in the gitops run below.
	existingTeam := &fleet.Team{ID: 42, Name: existingTeamName}
	savedTeams[existingTeamName] = &existingTeam

	ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
		return nil, nil
	}
	ds.GetVPPAppsFunc = func(ctx context.Context, teamID *uint) ([]fleet.VPPAppResponse, error) {
		return []fleet.VPPAppResponse{}, nil
	}
	ds.GetABMTokenCountFunc = func(ctx context.Context) (int, error) { return 0, nil }
	ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
		return []*fleet.CertificateTemplateResponseSummary{}, &fleet.PaginationMetadata{}, nil
	}
	ds.ListCertificateAuthoritiesFunc = func(ctx context.Context) ([]*fleet.CertificateAuthoritySummary, error) {
		return nil, nil
	}

	vppToken := &fleet.VPPTokenDB{
		ID: 1, OrgName: "Fleet", Location: "Earth", RenewDate: renewDate,
		Token: string(token), Teams: nil, CountryCode: "us",
	}
	tokensByTeams := make(map[uint]*fleet.VPPTokenDB)
	ds.UpdateVPPTokenTeamsFunc = func(ctx context.Context, id uint, teams []uint) (*fleet.VPPTokenDB, error) {
		for _, teamID := range teams {
			tokensByTeams[teamID] = vppToken
		}
		return vppToken, nil
	}
	// The server mutates the tokens it lists, and assignment decides which
	// fleets a token serves, so list a copy that reflects tokensByTeams.
	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
		tok := *vppToken
		tok.Teams = nil
		for teamID := range tokensByTeams {
			tok.Teams = append(tok.Teams, fleet.TeamTuple{ID: teamID})
		}
		return []*fleet.VPPTokenDB{&tok}, nil
	}
	ds.InsertOrReplaceMDMConfigAssetFunc = func(ctx context.Context, asset fleet.MDMConfigAsset) error { return nil }
	ds.HardDeleteMDMConfigAssetFunc = func(ctx context.Context, assetName fleet.MDMAssetName) error { return nil }
	ds.TeamLiteFunc = func(ctx context.Context, id uint) (*fleet.TeamLite, error) { return &fleet.TeamLite{}, nil }

	globalCfg := fmt.Sprintf(`
policies:
queries:
agent_options:
controls:
org_settings:
  mdm:
    volume_purchasing_program:
      - location: Earth
        fleets:
          - %q
          - %q
  server_settings:
    server_url: https://example.com
  org_info:
    org_name: Fleet
  secrets:
    - secret: "FLEET_GLOBAL_ENROLL_SECRET"
`, existingTeamName, newTeamName)

	newTeamCfg := fmt.Sprintf(`
name: %q
settings:
  secrets:
    - secret: "new-secret"
agent_options:
controls:
policies:
queries:
software:
  app_store_apps:
    - app_store_id: "1"
`, newTeamName)

	tmpDir := t.TempDir()
	globalFile := filepath.Join(tmpDir, "default.yml")
	require.NoError(t, os.WriteFile(globalFile, []byte(globalCfg), 0o600))
	newTeamFile := filepath.Join(tmpDir, "new-team.yml")
	require.NoError(t, os.WriteFile(newTeamFile, []byte(newTeamCfg), 0o600))

	// Only default.yml + the new team's file — the existing team's file is omitted.
	buf, err := fleetctltest.RunAppNoChecks([]string{
		"gitops", "-f", globalFile, "-f", newTeamFile,
	})
	require.NoError(t, err)
	assert.True(t, ds.UpdateVPPTokenTeamsFuncInvoked)
	assert.True(t, ds.SetTeamVPPAppsFuncInvoked)
	assert.Contains(t, buf.String(), fmt.Sprintf(fleetctl.ReapplyingTeamForVPPAppsMsg, newTeamName))
}

func TestGitOpsVPP(t *testing.T) {
	global := func(mdm string) string {
		return fmt.Sprintf(`
controls:
queries:
policies:
agent_options:
software:
org_settings:
  server_settings:
    server_url: "https://foo.example.com"
  org_info:
    org_name: GitOps Test
  secrets:
    - secret: "global"
  mdm:
    %s
 `, mdm)
	}

	team := func(name string) string {
		return fmt.Sprintf(`
name: %s
settings:
  secrets:
    - secret: "%s-secret"
agent_options:
controls:
policies:
queries:
software:
`, name, name)
	}

	workstations := team("💻 Workstations")
	iosTeam := team("📱🏢 Company-owned iPhones")
	ipadTeam := team("🔳🏢 Company-owned iPads")

	cases := []struct {
		name             string
		cfgs             []string
		dryRunAssertion  func(t *testing.T, vppTeams map[string][]string, out string, err error)
		realRunAssertion func(t *testing.T, vppTeams map[string][]string, out string, err error)
	}{
		{
			name: "new key all valid",
			cfgs: []string{
				global(`
                                  volume_purchasing_program:
                                    - location: Fleet Device Management Inc.
                                      fleets:
                                        - "💻 Workstations"
                                        - "📱🏢 Company-owned iPhones"
                                        - "🔳🏢 Company-owned iPads"`),
				workstations,
				iosTeam,
				ipadTeam,
			},
			dryRunAssertion: func(t *testing.T, vppTeams map[string][]string, out string, err error) {
				assert.NoError(t, err)
				assert.Empty(t, vppTeams)
				assert.Contains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, vppTeams map[string][]string, out string, err error) {
				assert.NoError(t, err)
				assert.Equal(t, map[string][]string{
					"Fleet Device Management Inc.": {"💻 Workstations", "📱🏢 Company-owned iPhones", "🔳🏢 Company-owned iPads"},
					"Acme Inc.":                    nil,
				}, vppTeams)
				assert.Contains(t, out, "[!] gitops succeeded")
			},
		},
		{
			name: "new key multiple elements",
			cfgs: []string{
				global(`
                                  volume_purchasing_program:
                                    - location: Acme Inc.
                                      fleets:
                                        - "💻 Workstations"
                                    - location: Fleet Device Management Inc.
                                      fleets:
                                        - "📱🏢 Company-owned iPhones"
                                        - "🔳🏢 Company-owned iPads"`),
				workstations,
				iosTeam,
				ipadTeam,
			},
			dryRunAssertion: func(t *testing.T, vppTeams map[string][]string, out string, err error) {
				assert.NoError(t, err)
				assert.Empty(t, vppTeams)
				assert.Contains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, vppTeams map[string][]string, out string, err error) {
				assert.NoError(t, err)
				assert.Equal(t, map[string][]string{
					"Fleet Device Management Inc.": {"📱🏢 Company-owned iPhones", "🔳🏢 Company-owned iPads"},
					"Acme Inc.":                    {"💻 Workstations"},
				}, vppTeams)
				assert.Contains(t, out, "[!] gitops succeeded")
			},
		},
		{
			name: "using an undefined team errors",
			cfgs: []string{
				global(`
                                  volume_purchasing_program:
                                    - location: Fleet Device Management Inc.
                                      fleets:
                                        - "💻 Workstations"
                                        - "📱🏢 Company-owned iPhones"
                                        - "🔳🏢 Company-owned iPads"`),
				workstations,
				ipadTeam,
			},
			dryRunAssertion: func(t *testing.T, vppTeams map[string][]string, out string, err error) {
				assert.ErrorContains(t, err, "volume_purchasing_program fleet 📱🏢 Company-owned iPhones not found in fleet configs")
			},
			realRunAssertion: func(t *testing.T, vppTeams map[string][]string, out string, err error) {
				assert.ErrorContains(t, err, "volume_purchasing_program fleet 📱🏢 Company-owned iPhones not found in fleet configs")
			},
		},
		{
			name: "Unassigned is supported",
			cfgs: []string{
				global(`
                                  volume_purchasing_program:
                                    - location: Fleet Device Management Inc.
                                      fleets:
                                        - "💻 Workstations"
                                        - "📱🏢 Company-owned iPhones"
                                        - "Unassigned"`),
				workstations,
				iosTeam,
			},
			dryRunAssertion: func(t *testing.T, vppTeams map[string][]string, out string, err error) {
				require.NoError(t, err)
				assert.Empty(t, vppTeams)
				assert.Contains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, vppTeams map[string][]string, out string, err error) {
				require.NoError(t, err)
				assert.Equal(t, map[string][]string{
					"Fleet Device Management Inc.": {"💻 Workstations", "📱🏢 Company-owned iPhones", "Unassigned"},
					"Acme Inc.":                    nil,
				}, vppTeams)
				assert.Contains(t, out, "[!] gitops succeeded")
			},
		},
		{
			name: "all teams is rejected",
			cfgs: []string{
				global(`
                        volume_purchasing_program:
                          - location: Fleet Device Management Inc.
                            fleets:
                              - "All teams"`),
				workstations,
				iosTeam,
			},
			dryRunAssertion: func(t *testing.T, vppTeams map[string][]string, out string, err error) {
				assert.ErrorContains(t, err, `"All teams" was removed in Fleet 5. Use "All fleets" instead.`)
			},
			realRunAssertion: func(t *testing.T, vppTeams map[string][]string, out string, err error) {
				assert.ErrorContains(t, err, `"All teams" was removed in Fleet 5. Use "All fleets" instead.`)
			},
		},
		{
			name: "all fleets is supported",
			cfgs: []string{
				global(`
                        volume_purchasing_program:
                          - location: Fleet Device Management Inc.
                            fleets:
                              - "All fleets"`),
				workstations,
				iosTeam,
			},
			dryRunAssertion: func(t *testing.T, vppTeams map[string][]string, out string, err error) {
				require.NoError(t, err)
				assert.Empty(t, vppTeams)
				assert.Contains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, vppTeams map[string][]string, out string, err error) {
				require.NoError(t, err)
				assert.Equal(t, map[string][]string{
					"Fleet Device Management Inc.": {"All fleets"},
					"Acme Inc.":                    nil,
				}, vppTeams)
				assert.Contains(t, out, "[!] gitops succeeded")
			},
		},
		{
			name: "not provided teams defaults to no team",
			cfgs: []string{
				global(`
                                  volume_purchasing_program:
                                    - location: Fleet Device Management Inc.
                                      fleets:`),
				workstations,
				ipadTeam,
			},
			dryRunAssertion: func(t *testing.T, vppTeams map[string][]string, out string, err error) {
				assert.NoError(t, err)
				assert.Empty(t, vppTeams)
				assert.Contains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, vppTeams map[string][]string, out string, err error) {
				assert.NoError(t, err)
				assert.Equal(t, map[string][]string{
					"Fleet Device Management Inc.": nil,
					"Acme Inc.":                    nil,
				}, vppTeams)
				assert.Contains(t, out, "[!] gitops succeeded")
			},
		},
		{
			name: "non existent location fails",
			cfgs: []string{
				global(`
                                  volume_purchasing_program:
                                    - location: Does not exist
                                      fleets:`),
				workstations,
				ipadTeam,
			},
			dryRunAssertion: func(t *testing.T, vppTeams map[string][]string, out string, err error) {
				require.ErrorContains(t, err, "token with organization unit Does not exist doesn't exist")
				assert.Empty(t, vppTeams)
				assert.NotContains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, vppTeams map[string][]string, out string, err error) {
				require.ErrorContains(t, err, "token with organization unit Does not exist doesn't exist")
				assert.Empty(t, vppTeams)
				assert.NotContains(t, out, "[!] gitops dry run succeeded")
			},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			ds, _, savedTeams := testing_utils.SetupFullGitOpsPremiumServer(t)
			// No existing labels — this test doesn't test label behavior.
			ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
				return nil, nil
			}

			vppTokens := []*fleet.VPPTokenDB{
				{ID: 1, Location: "Fleet Device Management Inc.", CountryCode: "us"},
				{ID: 2, Location: "Acme Inc.", CountryCode: "us"},
			}
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
				return vppTokens, nil
			}
			// The config doesn't save VPP assignments, so record what's applied to each token.
			vppTeamIDs := map[string][]uint{}
			ds.UpdateVPPTokenTeamsFunc = func(ctx context.Context, id uint, teams []uint) (*fleet.VPPTokenDB, error) {
				for _, tok := range vppTokens {
					if tok.ID == id {
						vppTeamIDs[tok.Location] = teams
					}
				}
				return &fleet.VPPTokenDB{ID: id}, nil
			}
			vppTeams := func() map[string][]string {
				teamNames := map[uint]string{0: fleet.DisplayNameNoTeam}
				for _, tm := range savedTeams {
					teamNames[(*tm).ID] = (*tm).Name
				}
				byLocation := make(map[string][]string, len(vppTeamIDs))
				for loc, ids := range vppTeamIDs {
					switch {
					case ids == nil:
						byLocation[loc] = nil
					case len(ids) == 0:
						byLocation[loc] = []string{fleet.DisplayNameAllTeams}
					default:
						for _, id := range ids {
							byLocation[loc] = append(byLocation[loc], teamNames[id])
						}
					}
				}
				return byLocation
			}

			ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
				return []*fleet.ABMToken{{OrganizationName: "Fleet Device Management Inc."}, {OrganizationName: "Foo Inc."}}, nil
			}
			ds.GetABMTokenCountFunc = func(ctx context.Context) (int, error) {
				return 1, nil
			}

			ds.TeamsSummaryFunc = func(ctx context.Context) ([]*fleet.TeamSummary, error) {
				var res []*fleet.TeamSummary
				for _, tm := range savedTeams {
					res = append(res, &fleet.TeamSummary{Name: (*tm).Name, ID: (*tm).ID})
				}
				return res, nil
			}

			ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error {
				return nil
			}

			ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
				return []*fleet.CertificateTemplateResponseSummary{}, &fleet.PaginationMetadata{}, nil
			}

			ds.ListCertificateAuthoritiesFunc = func(ctx context.Context) ([]*fleet.CertificateAuthoritySummary, error) {
				return nil, nil
			}
			ds.TeamLiteFunc = func(ctx context.Context, id uint) (*fleet.TeamLite, error) {
				return &fleet.TeamLite{}, nil
			}

			args := []string{"gitops"}
			for _, cfg := range tt.cfgs {
				if cfg != "" {
					tmpFile, err := os.CreateTemp(t.TempDir(), "*.yml")
					require.NoError(t, err)
					_, err = tmpFile.WriteString(cfg)
					require.NoError(t, err)
					args = append(args, "-f", tmpFile.Name())
				}
			}

			// Dry run
			out, err := fleetctltest.RunAppNoChecks(append(args, "--dry-run"))
			tt.dryRunAssertion(t, vppTeams(), out.String(), err)
			if t.Failed() {
				t.FailNow()
			}

			// Real run
			out, err = fleetctltest.RunAppNoChecks(args)
			tt.realRunAssertion(t, vppTeams(), out.String(), err)

			// Second real run, now that all the teams are saved
			out, err = fleetctltest.RunAppNoChecks(args)
			tt.realRunAssertion(t, vppTeams(), out.String(), err)
		})
	}
}

// TestGitOpsTeamVPPAppleConfiguration covers the iOS / iPadOS managed app
// configuration path through gitops apply: a configuration.path file is read
// from disk, validated, and reaches SetTeamVPPApps as raw XML bytes; invalid
// XML or unsupported Fleet variables are rejected; and an absent configuration
// block clears any previously stored configuration.
func TestGitOpsTeamVPPAppleConfiguration(t *testing.T) {
	testing_utils.StartAndServeVPPServer(t)

	xmlPath := "../../fleetctl/testdata/gitops/team_vpp_ios_config.xml"
	wantXML, err := os.ReadFile(xmlPath)
	require.NoError(t, err)

	cases := []struct {
		name    string
		yaml    string
		wantErr string
		// expectConfig is the expected value of VPPAppTeam.Configuration the
		// datastore receives. Empty means SetTeamVPPApps should be called with
		// no configuration (clear).
		expectConfig []byte
	}{
		{
			name:         "valid configuration is read, validated, and stored as raw XML",
			yaml:         "../../fleetctl/testdata/gitops/team_vpp_ios_with_config.yml",
			expectConfig: wantXML,
		},
		{
			name:    "invalid Fleet variable is rejected",
			yaml:    "../../fleetctl/testdata/gitops/team_vpp_ios_with_invalid_config.yml",
			wantErr: "unsupported variable $FLEET_VAR_NDES_SCEP_PROXY_URL",
		},
		{
			name: "missing configuration clears any prior configuration",
			yaml: "../../fleetctl/testdata/gitops/team_vpp_ios_no_config.yml",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
			renewDate := time.Now().Add(24 * time.Hour)
			token, err := test.CreateVPPTokenEncoded(renewDate, "fleet", "ca")
			require.NoError(t, err)

			var capturedApps []fleet.VPPAppTeam
			ds.SetTeamVPPAppsFunc = func(ctx context.Context, teamID *uint, apps []fleet.VPPAppTeam, _ map[string]uint) (bool, error) {
				capturedApps = append(capturedApps, apps...)
				return false, nil
			}
			ds.BatchInsertVPPAppsFunc = func(ctx context.Context, apps []*fleet.VPPApp) error {
				return nil
			}
			ds.GetVPPAppsFunc = func(ctx context.Context, teamID *uint) ([]fleet.VPPAppResponse, error) {
				return []fleet.VPPAppResponse{}, nil
			}
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
				return []*fleet.VPPTokenDB{{
					ID:          1,
					OrgName:     "Fleet",
					Location:    "Earth",
					RenewDate:   renewDate,
					Token:       string(token),
					Teams:       []fleet.TeamTuple{},
					CountryCode: "us",
				}}, nil
			}
			ds.GetSoftwareCategoryNameToIDMapFunc = func(ctx context.Context, teamID uint, names []string) (map[string]uint, error) {
				return map[string]uint{}, nil
			}
			ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
				return []*fleet.CertificateTemplateResponseSummary{}, &fleet.PaginationMetadata{}, nil
			}
			ds.ListCertificateAuthoritiesFunc = func(ctx context.Context) ([]*fleet.CertificateAuthoritySummary, error) {
				return nil, nil
			}
			ds.InsertOrReplaceMDMConfigAssetFunc = func(ctx context.Context, asset fleet.MDMConfigAsset) error {
				return nil
			}
			ds.HardDeleteMDMConfigAssetFunc = func(ctx context.Context, assetName fleet.MDMAssetName) error {
				return nil
			}

			_, err = fleetctltest.RunAppNoChecks([]string{"gitops", "-f", c.yaml})

			if c.wantErr != "" {
				require.ErrorContains(t, err, c.wantErr)
				return
			}
			require.NoError(t, err)
			require.True(t, ds.SetTeamVPPAppsFuncInvoked)
			require.Len(t, capturedApps, 1)
			require.Equal(t, c.expectConfig, capturedApps[0].Configuration)
		})
	}
}

// TestGitOpsTeamInHouseAppleConfiguration covers the iOS / iPadOS in-house app
// (.ipa) managed configuration path through gitops apply: a configuration.path
// file is read from disk, validated, and reaches BatchSetInHouseAppsInstallers
// as raw XML bytes; invalid XML or unsupported Fleet variables are rejected;
// and an absent configuration block clears any previously stored configuration.
func TestGitOpsTeamInHouseAppleConfiguration(t *testing.T) {
	testing_utils.StartSoftwareInstallerServer(t)
	testing_utils.StartAndServeVPPServer(t)

	xmlPath := "../../fleetctl/testdata/gitops/team_in_house_config.xml"
	wantXML, err := os.ReadFile(xmlPath)
	require.NoError(t, err)

	cases := []struct {
		name         string
		yaml         string
		wantErr      string
		expectConfig []byte
	}{
		{
			name:         "valid configuration is read, validated, and stored as raw XML",
			yaml:         "../../fleetctl/testdata/gitops/team_in_house_with_config.yml",
			expectConfig: wantXML,
		},
		{
			name:    "invalid Fleet variable is rejected",
			yaml:    "../../fleetctl/testdata/gitops/team_in_house_with_invalid_config.yml",
			wantErr: "unsupported variable $FLEET_VAR_NDES_SCEP_CHALLENGE",
		},
		{
			name: "missing configuration produces no configuration on the payload",
			yaml: "../../fleetctl/testdata/gitops/team_software_installer_valid_ipa.yml",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

			var capturedInstallers []*fleet.UploadSoftwareInstallerPayload
			ds.BatchSetInHouseAppsInstallersFunc = func(ctx context.Context, tmID *uint, installers []*fleet.UploadSoftwareInstallerPayload) error {
				capturedInstallers = append(capturedInstallers, installers...)
				return nil
			}
			ds.BatchSetSoftwareInstallersFunc = func(ctx context.Context, tmID *uint, installers []*fleet.UploadSoftwareInstallerPayload) ([]uint, error) {
				return nil, nil
			}
			ds.GetTeamsWithInstallerByHashFunc = func(ctx context.Context, sha256, url string) (map[uint][]*fleet.ExistingSoftwareInstaller, error) {
				return map[uint][]*fleet.ExistingSoftwareInstaller{}, nil
			}
			ds.GetInstallerByTeamAndURLFunc = func(ctx context.Context, teamID *uint, url string) (*fleet.ExistingSoftwareInstaller, error) {
				return nil, nil
			}
			ds.GetSoftwareCategoryNameToIDMapFunc = func(ctx context.Context, teamID uint, names []string) (map[string]uint, error) {
				return map[string]uint{}, nil
			}
			ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
				return []*fleet.CertificateTemplateResponseSummary{}, &fleet.PaginationMetadata{}, nil
			}
			ds.ListCertificateAuthoritiesFunc = func(ctx context.Context) ([]*fleet.CertificateAuthoritySummary, error) {
				return nil, nil
			}
			ds.InsertOrReplaceMDMConfigAssetFunc = func(ctx context.Context, asset fleet.MDMConfigAsset) error {
				return nil
			}
			ds.HardDeleteMDMConfigAssetFunc = func(ctx context.Context, assetName fleet.MDMAssetName) error {
				return nil
			}

			_, err := fleetctltest.RunAppNoChecks([]string{"gitops", "-f", c.yaml})

			if c.wantErr != "" {
				require.ErrorContains(t, err, c.wantErr)
				return
			}
			require.NoError(t, err)
			require.NotEmpty(t, capturedInstallers, "expected BatchSetInHouseAppsInstallers to be called")
			// .ipa generates two installers (iOS + iPadOS). All of them should
			// carry the same Configuration value.
			for _, inst := range capturedInstallers {
				require.Equal(t, c.expectConfig, inst.Configuration)
			}
		})
	}
}

func TestGitOpsSoftwareDownloadProgress(t *testing.T) {
	testing_utils.StartSoftwareInstallerServer(t)
	dev_mode.SetOverride("FLEET_DEV_BATCH_RETRY_INTERVAL", "1s")
	t.Cleanup(func() { dev_mode.ClearOverride("FLEET_DEV_BATCH_RETRY_INTERVAL") })

	file := "../../fleetctl/testdata/gitops/team_software_installer_valid.yml"

	// The batch needs these to get as far as downloading; the harness doesn't set them.
	setupSoftwareMocks := func(t *testing.T) map[string]**fleet.Team {
		ds, _, savedTeams := testing_utils.SetupFullGitOpsPremiumServer(t)
		ds.GetTeamsWithInstallerByHashFunc = func(ctx context.Context, sha256, url string) (map[uint][]*fleet.ExistingSoftwareInstaller, error) {
			return map[uint][]*fleet.ExistingSoftwareInstaller{}, nil
		}
		ds.GetInstallerByTeamAndURLFunc = func(ctx context.Context, teamID *uint, url string) (*fleet.ExistingSoftwareInstaller, error) {
			return nil, nil
		}
		ds.GetSoftwareCategoryNameToIDMapFunc = func(ctx context.Context, teamID uint, names []string) (map[string]uint, error) {
			return map[string]uint{}, nil
		}
		return savedTeams
	}

	t.Run("a package Fleet downloads reports its progress", func(t *testing.T) {
		setupSoftwareMocks(t)

		out, err := fleetctltest.RunAppNoChecks([]string{"gitops", "-f", file})
		require.NoError(t, err)
		require.Contains(t, out.String(), "[+] applying 2 software packages for fleet "+teamName+"\n")
		require.Contains(t, out.String(), "[+] downloading software package - ruby.deb ...\n")
		require.Contains(t, out.String(), "[+] downloaded software package - ruby.deb\n")
		require.Contains(t, out.String(), "[+] applied 2 software packages for fleet "+teamName+"\n")
	})

	t.Run("a dry run for an existing fleet reports the same progress", func(t *testing.T) {
		// A dry run for a fleet that doesn't exist yet never starts a batch, so there is
		// nothing to download and nothing to report.
		savedTeams := setupSoftwareMocks(t)
		team := &fleet.Team{ID: 1, Name: teamName}
		savedTeams[teamName] = &team

		out, err := fleetctltest.RunAppNoChecks([]string{"gitops", "--dry-run", "-f", file})
		require.NoError(t, err)
		require.Contains(t, out.String(), "[+] downloading software package - ruby.deb ...\n")
		require.Contains(t, out.String(), "[+] downloaded software package - ruby.deb\n")
		require.Contains(t, out.String(), "[+] would've applied 2 software packages for fleet "+teamName+"\n")
	})

	t.Run("a script package stays out of the progress, since nothing is downloaded for it", func(t *testing.T) {
		setupSoftwareMocks(t)

		out, err := fleetctltest.RunAppNoChecks([]string{"gitops", "-f", "../../fleetctl/testdata/gitops/team_software_script_package.yml"})
		require.NoError(t, err)
		// The counts prove the script package was in the batch, not just missing from it.
		require.Contains(t, out.String(), "[+] applying 2 software packages for fleet "+teamName+"\n")
		require.Contains(t, out.String(), "[+] downloaded software package - ruby.deb\n")
		require.NotContains(t, out.String(), "install_ruby.sh")
		require.Contains(t, out.String(), "[+] applied 2 software packages for fleet "+teamName+"\n")
	})

	t.Run("a package Fleet can't download reports the failure", func(t *testing.T) {
		setupSoftwareMocks(t)

		out, err := fleetctltest.RunAppNoChecks([]string{"gitops", "-f", "../../fleetctl/testdata/gitops/team_software_installer_not_found.yml"})
		require.Error(t, err)
		require.Contains(t, out.String(), "Error: could not download software package notfound.deb\n")
		require.NotContains(t, out.String(), "[+] downloaded software package - notfound.deb")
	})
}

// A token that default.yml moves to a fleet created in the same run must keep its current fleets
// until that fleet exists, so a run that fails in between doesn't clear them.
func TestGitOpsMissingTeamKeepsReplacedAssignments(t *testing.T) {
	testing_utils.StartAndServeVPPServer(t)

	for _, tc := range []struct {
		name             string
		hostExpiryWindow int
		fleetAHasApps    bool
		wantErr          string
	}{
		{name: "new fleet fails to apply", hostExpiryWindow: 0, wantErr: "host expiry window must be a positive number"},
		{name: "replaced fleet still has App Store apps", hostExpiryWindow: 30, fleetAHasApps: true, wantErr: `doesn't assign one to fleet "Fleet A"`},
		{name: "new fleet applies", hostExpiryWindow: 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds, _, savedTeams := testing_utils.SetupFullGitOpsPremiumServer(t)

			fleetA, fleetB := &fleet.Team{ID: 42, Name: "Fleet A"}, &fleet.Team{ID: 43, Name: "Fleet B"}
			savedTeams[fleetA.Name] = &fleetA
			savedTeams[fleetB.Name] = &fleetB

			ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
				return nil, nil
			}
			ds.GetVPPAppsFunc = func(ctx context.Context, teamID *uint) ([]fleet.VPPAppResponse, error) {
				return []fleet.VPPAppResponse{}, nil
			}
			ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
				return []*fleet.CertificateTemplateResponseSummary{}, &fleet.PaginationMetadata{}, nil
			}
			ds.ListCertificateAuthoritiesFunc = func(ctx context.Context) ([]*fleet.CertificateAuthoritySummary, error) {
				return nil, nil
			}
			ds.InsertOrReplaceMDMConfigAssetFunc = func(ctx context.Context, asset fleet.MDMConfigAsset) error { return nil }
			ds.HardDeleteMDMConfigAssetFunc = func(ctx context.Context, assetName fleet.MDMAssetName) error { return nil }
			ds.TeamLiteFunc = func(ctx context.Context, id uint) (*fleet.TeamLite, error) { return &fleet.TeamLite{}, nil }

			// The server changes the tokens it lists, so list copies.
			abmToken := fleet.ABMToken{
				ID: 1, OrganizationName: "Fleet ABM",
				MacOSDefaultTeamID: &fleetA.ID, MacOSTeam: fleet.ABMTokenTeam{ID: fleetA.ID, Name: fleetA.Name},
				IOSDefaultTeamID: &fleetB.ID, IOSTeam: fleet.ABMTokenTeam{ID: fleetB.ID, Name: fleetB.Name},
			}
			ds.GetABMTokenCountFunc = func(ctx context.Context) (int, error) { return 1, nil }
			ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
				tok := abmToken
				return []*fleet.ABMToken{&tok}, nil
			}
			var macOSSaves, iOSSaves []uint
			ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error {
				macOSSaves = append(macOSSaves, ptr.ValOrZero(tok.MacOSDefaultTeamID))
				iOSSaves = append(iOSSaves, ptr.ValOrZero(tok.IOSDefaultTeamID))
				return nil
			}

			vppToken := fleet.VPPTokenDB{
				ID: 1, OrgName: "Fleet", Location: "Earth", RenewDate: time.Now().Add(24 * time.Hour), CountryCode: "us",
				Teams: []fleet.TeamTuple{{ID: fleetA.ID, Name: fleetA.Name}, {ID: fleetB.ID, Name: fleetB.Name}},
			}
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
				tok := vppToken
				return []*fleet.VPPTokenDB{&tok}, nil
			}
			var vppSaves [][]uint
			ds.UpdateVPPTokenTeamsFunc = func(ctx context.Context, id uint, teams []uint) (*fleet.VPPTokenDB, error) {
				vppSaves = append(vppSaves, teams)
				return &vppToken, nil
			}

			tmpDir := t.TempDir()
			globalFile := filepath.Join(tmpDir, "default.yml")
			require.NoError(t, os.WriteFile(globalFile, []byte(`
policies:
queries:
agent_options:
controls:
org_settings:
  mdm:
    apple_business:
      - organization_name: Fleet ABM
        macos_fleet: Brand New Fleet
        ios_fleet: Fleet B
    volume_purchasing_program:
      - location: Earth
        fleets:
          - Brand New Fleet
          - Fleet B
  server_settings:
    server_url: https://example.com
  org_info:
    org_name: Fleet
  secrets:
    - secret: "global-secret"
`), 0o600))
			newFleetFile := filepath.Join(tmpDir, "brand-new-fleet.yml")
			require.NoError(t, os.WriteFile(newFleetFile, fmt.Appendf(nil, `
name: Brand New Fleet
settings:
  secrets:
    - secret: "new-secret"
  host_expiry_settings:
    host_expiry_enabled: true
    host_expiry_window: %d
agent_options:
controls:
policies:
queries:
software:
`, tc.hostExpiryWindow), 0o600))

			args := []string{"gitops", "-f", globalFile, "-f", newFleetFile}
			if tc.fleetAHasApps {
				fleetAFile := filepath.Join(tmpDir, "fleet-a.yml")
				require.NoError(t, os.WriteFile(fleetAFile, []byte(`
name: Fleet A
settings:
  secrets:
    - secret: "fleet-a-secret"
agent_options:
controls:
policies:
queries:
software:
  app_store_apps:
    - app_store_id: "1"
`), 0o600))
				args = append(args, "-f", fleetAFile)
			}

			_, err := fleetctltest.RunAppNoChecks(args)

			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				assert.Equal(t, []uint{fleetA.ID}, macOSSaves)
				assert.Equal(t, []uint{fleetB.ID}, iOSSaves)
				require.Len(t, vppSaves, 1)
				assert.ElementsMatch(t, []uint{fleetA.ID, fleetB.ID}, vppSaves[0])
				return
			}

			require.NoError(t, err)
			require.Contains(t, savedTeams, "Brand New Fleet")
			newFleetID := (*savedTeams["Brand New Fleet"]).ID
			assert.Equal(t, []uint{fleetA.ID, newFleetID}, macOSSaves)
			assert.Equal(t, []uint{fleetB.ID, fleetB.ID}, iOSSaves)
			require.Len(t, vppSaves, 2)
			assert.ElementsMatch(t, []uint{fleetA.ID, fleetB.ID}, vppSaves[0])
			assert.ElementsMatch(t, []uint{newFleetID, fleetB.ID}, vppSaves[1])
		})
	}
}
