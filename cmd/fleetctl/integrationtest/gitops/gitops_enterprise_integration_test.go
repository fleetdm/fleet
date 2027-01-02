package gitops

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"text/template"
	"time"

	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"

	"github.com/fleetdm/fleet/v4/cmd/fleetctl/fleetctl/fleetctltest"
	"github.com/fleetdm/fleet/v4/cmd/fleetctl/fleetctl/testing_utils"
	"github.com/fleetdm/fleet/v4/cmd/fleetctl/integrationtest"
	ma "github.com/fleetdm/fleet/v4/ee/maintained-apps"
	"github.com/fleetdm/fleet/v4/ee/server/service/digicert"
	"github.com/fleetdm/fleet/v4/ee/server/service/ejbca/ejbcatest"
	"github.com/fleetdm/fleet/v4/ee/server/service/scep"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/datastore/filesystem"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/datastore/redis/redistest"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	appleMdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/vpp"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/tokenpki"
	mock_pkg "github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/platform/logging"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/service"
	"github.com/fleetdm/fleet/v4/server/service/integrationtest/scep_server"
	"github.com/fleetdm/fleet/v4/server/service/svctest"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/ghodss/yaml"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

func TestIntegrationsEnterpriseGitops(t *testing.T) {
	testingSuite := new(enterpriseIntegrationGitopsTestSuite)
	testingSuite.WithServer.Suite = &testingSuite.Suite
	suite.Run(t, testingSuite)
}

type enterpriseIntegrationGitopsTestSuite struct {
	suite.Suite
	integrationtest.WithServer
	fleetCfg               config.FleetConfig
	softwareTitleIconStore fleet.SoftwareTitleIconStore
	iconDir                string
	activityMock           *mock_pkg.MockActivityService
}

func (s *enterpriseIntegrationGitopsTestSuite) SetupSuite() {
	s.WithDS.SetupSuite("enterpriseIntegrationGitopsTestSuite")

	appConf, err := s.DS.AppConfig(context.Background())
	require.NoError(s.T(), err)
	appConf.MDM.EnabledAndConfigured = true
	appConf.MDM.AppleBMEnabledAndConfigured = true
	err = s.DS.SaveAppConfig(context.Background(), appConf)
	require.NoError(s.T(), err)

	testCert, testKey, err := appleMdm.NewSCEPCACertKey()
	require.NoError(s.T(), err)
	testCertPEM := tokenpki.PEMCertificate(testCert.Raw)
	testKeyPEM := tokenpki.PEMRSAPrivateKey(testKey)

	fleetCfg := config.TestConfig()
	config.SetTestMDMConfig(s.T(), &fleetCfg, testCertPEM, testKeyPEM, "../../../../server/service/testdata")
	fleetCfg.Osquery.EnrollCooldown = 0

	err = s.DS.InsertMDMConfigAssets(context.Background(), []fleet.MDMConfigAsset{
		{Name: fleet.MDMAssetAPNSCert, Value: testCertPEM},
		{Name: fleet.MDMAssetAPNSKey, Value: testKeyPEM},
		{Name: fleet.MDMAssetCACert, Value: testCertPEM},
		{Name: fleet.MDMAssetCAKey, Value: testKeyPEM},
	}, nil)
	require.NoError(s.T(), err)

	mdmStorage, err := s.DS.NewMDMAppleMDMStorage()
	require.NoError(s.T(), err)
	depStorage, err := s.DS.NewMDMAppleDEPStorage()
	require.NoError(s.T(), err)
	scepStorage, err := s.DS.NewSCEPDepot()
	require.NoError(s.T(), err)
	redisPool := redistest.SetupRedis(s.T(), "zz", false, false, false)

	// Create a software title icon store
	iconDir := s.T().TempDir()
	softwareTitleIconStore, err := filesystem.NewSoftwareTitleIconStore(iconDir)
	require.NoError(s.T(), err)
	s.softwareTitleIconStore = softwareTitleIconStore
	s.iconDir = iconDir

	serverConfig := service.TestServerOpts{
		License: &fleet.LicenseInfo{
			Tier: fleet.TierPremium,
		},
		FleetConfig:            &fleetCfg,
		MDMStorage:             mdmStorage,
		DEPStorage:             depStorage,
		SCEPStorage:            scepStorage,
		Pool:                   redisPool,
		APNSTopic:              "com.apple.mgmt.External.10ac3ce5-4668-4e58-b69a-b2b5ce667589",
		SCEPConfigService:      scep.NewSCEPConfigService(slog.New(slog.NewTextHandler(os.Stdout, nil)), nil),
		DigiCertService:        digicert.NewService(),
		SoftwareTitleIconStore: softwareTitleIconStore,
	}
	err = s.DS.InsertMDMConfigAssets(context.Background(), []fleet.MDMConfigAsset{
		{Name: fleet.MDMAssetSCEPChallenge, Value: []byte("scepchallenge")},
	}, nil)
	require.NoError(s.T(), err)

	if os.Getenv("FLEET_INTEGRATION_TESTS_DISABLE_LOG") != "" {
		serverConfig.Logger = slog.New(slog.DiscardHandler)
	}
	users, server := svctest.RunServerForTestsWithDS(s.T(), s.DS, &serverConfig)
	s.activityMock = serverConfig.ActivityMock
	s.T().Setenv("FLEET_SERVER_ADDRESS", server.URL) // fleetctl always uses this env var in tests
	s.Server = server
	s.Users = users
	s.fleetCfg = fleetCfg

	appConf, err = s.DS.AppConfig(context.Background())
	require.NoError(s.T(), err)
	appConf.ServerSettings.ServerURL = server.URL
	// Disable gitops exceptions so that existing tests can freely use labels, secrets, etc. in their YAML.
	// Tests that specifically test exception enforcement should re-enable them.
	appConf.GitOpsConfig.Exceptions = fleet.GitOpsExceptions{}
	err = s.DS.SaveAppConfig(context.Background(), appConf)
	require.NoError(s.T(), err)
}

func (s *enterpriseIntegrationGitopsTestSuite) TearDownSuite() {
	appConf, err := s.DS.AppConfig(context.Background())
	require.NoError(s.T(), err)
	appConf.MDM.EnabledAndConfigured = false
	err = s.DS.SaveAppConfig(context.Background(), appConf)
	require.NoError(s.T(), err)
}

func (s *enterpriseIntegrationGitopsTestSuite) TearDownTest() {
	t := s.T()
	ctx := context.Background()

	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		// Delete certificate templates before CAs and teams to avoid FK constraints.
		if _, err := q.ExecContext(ctx, `DELETE FROM certificate_templates`); err != nil {
			return err
		}
		_, err := q.ExecContext(ctx, `DELETE FROM certificate_authorities`)
		return err
	})

	teams, err := s.DS.ListTeams(ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.ListOptions{})
	require.NoError(t, err)
	for _, tm := range teams {
		err := s.DS.DeleteTeam(ctx, tm.ID)
		require.NoError(t, err)
	}

	// Delete policies in "Unassigned" (the others are deleted in ts.DS.DeleteTeam above).
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM policies WHERE team_id = 0;`)
		return err
	})
	// Clean software installers in "Unassigned" (the others are deleted in ts.DS.DeleteTeam above).
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM software_installers WHERE global_or_team_id = 0;`)
		return err
	})

	vppTokens, err := s.DS.ListVPPTokens(ctx)
	require.NoError(t, err)
	for _, tok := range vppTokens {
		err := s.DS.DeleteVPPToken(ctx, tok.ID)
		require.NoError(t, err)
	}

	mysqltest.ExecAdhocSQL(t, s.DS, func(tx sqlx.ExtContext) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM vpp_apps;")
		return err
	})
	mysqltest.ExecAdhocSQL(t, s.DS, func(tx sqlx.ExtContext) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM in_house_apps;")
		return err
	})

	lbls, err := s.DS.ListLabels(ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.ListOptions{}, false)
	require.NoError(t, err)
	for _, lbl := range lbls {
		if lbl.LabelType != fleet.LabelTypeBuiltIn {
			err := s.DS.DeleteLabel(ctx, lbl.ID)
			require.NoError(t, err)
		}
	}
}

func (s *enterpriseIntegrationGitopsTestSuite) assertDryRunOutput(t *testing.T, output string) {
	s.assertDryRunOutputWithDeprecation(t, output, false)
}

func (s *enterpriseIntegrationGitopsTestSuite) assertDryRunOutputWithDeprecation(t *testing.T, output string, expectDeprecation bool) {
	var sawDeprecation bool
	allowedVerbs := []string{
		"moved",
		"deleted",
		"updated",
		"applied",
		"added",
		"created",
		"set",
	}
	// A dry run downloads software packages in full, so it reports each download as it
	// happens. Those lines say what it did, not what it would do.
	pattern := fmt.Sprintf("\\[([+\\-!])] (would've (%s)|downloading|downloaded|skipped)", strings.Join(allowedVerbs, "|"))
	reg := regexp.MustCompile(pattern)
	for line := range strings.SplitSeq(output, "\n") {
		if expectDeprecation && line != "" && strings.Contains(line, "is deprecated") {
			sawDeprecation = true
			continue
		}
		if line != "" && !strings.Contains(line, "succeeded") {
			assert.Regexp(t, reg, line, "on dry run")
		}
	}
	if expectDeprecation {
		assert.True(t, sawDeprecation, "expected to see deprecation warning in dry run output")
	}
}

func (s *enterpriseIntegrationGitopsTestSuite) assertRealRunOutput(t *testing.T, output string) {
	s.assertRealRunOutputWithDeprecation(t, output, false)
}

func (s *enterpriseIntegrationGitopsTestSuite) assertRealRunOutputWithDeprecation(t *testing.T, output string, allowDeprecation bool) {
	allowedVerbs := []string{
		"moving",
		"deleted",
		"updated",
		"applied",
		"added",
		"created",
		"set",
		"applying",    // this is used when doing groups operations before the operation starts, e.g. "Applying 10 policies"
		"deleting",    // ditto
		"downloading", // software packages report each download as it starts
		"downloaded",  // ditto, as it finishes
		"skipped",     // ditto, for a package already in storage
	}
	pattern := fmt.Sprintf("\\[([+\\-!])] (%s)", strings.Join(allowedVerbs, "|"))
	reg := regexp.MustCompile(pattern)
	for line := range strings.SplitSeq(output, "\n") {
		if allowDeprecation && line != "" && strings.Contains(line, "is deprecated") {
			continue
		}
		if line != "" && !strings.Contains(line, "succeeded") {
			assert.Regexp(t, reg, line, "on real run")
		}
	}
}

// TestFleetGitops runs `fleetctl gitops` on the scaffold generated by `fleetctl new`,
// validating the starter files customers actually get.
func (s *enterpriseIntegrationGitopsTestSuite) TestFleetGitops() {
	t := s.T()
	t.Setenv("FLEET_ENABLE_LOG_TOPICS", logging.DeprecatedFieldTopic)

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	// Generate the starter GitOps files
	repoDir := path.Join(t.TempDir(), "it-and-security")
	_ = fleetctltest.RunAppForTest(t, []string{"new", "--org-name", "Fleet Device Management", "--dir", repoDir})
	// Fleet files are also applied on their own, and they reference files next to their directory.
	t.Chdir(repoDir)

	// Set the required environment variables
	t.Setenv("FLEET_URL", s.Server.URL)
	globalFile := path.Join(repoDir, "default.yml")
	fleetsDir := path.Join(repoDir, "fleets")
	teamFiles, err := os.ReadDir(fleetsDir)
	require.NoError(t, err)
	teamFileNames := make([]string, 0, len(teamFiles))
	for _, file := range teamFiles {
		if filepath.Ext(file.Name()) == ".yml" {
			teamFileNames = append(teamFileNames, path.Join(fleetsDir, file.Name()))
		}
	}
	require.NotEmpty(t, teamFileNames, "expected the scaffold to contain fleet files")

	// The pristine scaffold has empty directories, so "glob pattern ... matched no
	// files" warnings are expected here.
	globWarning := regexp.MustCompile(`(?m)^.*glob pattern .* matched no.*\n?`)
	run := func(args ...string) string {
		return globWarning.ReplaceAllString(fleetctltest.RunAppForTest(t, args), "")
	}

	// Create a team to be deleted.
	deletedTeamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	const deletedTeamName = "team_to_be_deleted"

	_, err = deletedTeamFile.WriteString(
		fmt.Sprintf(
			`
controls:
software:
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"deleted_team_secret"}]
`, deletedTeamName,
		),
	)
	require.NoError(t, err)

	test.CreateInsertGlobalVPPToken(t, s.DS)

	// Apply the team to be deleted
	s.assertRealRunOutput(t, run("gitops", "--config", fleetctlConfig.Name(), "-f", deletedTeamFile.Name()))

	// Dry run. The strict (no-deprecation) asserts also guard against the scaffold
	// picking up deprecated keys.
	s.assertDryRunOutput(t, run("gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "--dry-run"))
	for _, fileName := range teamFileNames {
		s.assertDryRunOutput(t, run("gitops", "--config", fleetctlConfig.Name(), "-f", fileName, "--dry-run"))
	}

	// Dry run with all the files
	args := []string{"gitops", "--config", fleetctlConfig.Name(), "--dry-run", "--delete-other-fleets", "-f", globalFile}
	for _, fileName := range teamFileNames {
		args = append(args, "-f", fileName)
	}
	s.assertDryRunOutput(t, run(args...))

	// Real run with all the files, but don't delete other teams
	args = []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile}
	for _, fileName := range teamFileNames {
		args = append(args, "-f", fileName)
	}
	s.assertRealRunOutput(t, run(args...))

	// Check that all the teams exist. The scaffold fleets have no enroll secrets, so
	// count the per-team "kind" documents rather than secret fields.
	teamsJSON := fleetctltest.RunAppForTest(t, []string{"get", "fleets", "--config", fleetctlConfig.Name(), "--json"})
	assert.Equal(t, len(teamFileNames)+1, strings.Count(teamsJSON, `"kind":"fleet"`))

	// Real run with all the files, and delete other teams
	args = []string{"gitops", "--config", fleetctlConfig.Name(), "--delete-other-fleets", "-f", globalFile}
	for _, fileName := range teamFileNames {
		args = append(args, "-f", fileName)
	}
	s.assertRealRunOutput(t, run(args...))

	// Check that only the right teams exist
	teamsJSON = fleetctltest.RunAppForTest(t, []string{"get", "fleets", "--config", fleetctlConfig.Name(), "--json"})
	assert.Equal(t, len(teamFileNames), strings.Count(teamsJSON, `"kind":"fleet"`))
	assert.NotContains(t, teamsJSON, deletedTeamName)

	// Real run with one file at a time
	s.assertRealRunOutput(t, run("gitops", "--config", fleetctlConfig.Name(), "-f", globalFile))
	for _, fileName := range teamFileNames {
		s.assertRealRunOutput(t, run("gitops", "--config", fleetctlConfig.Name(), "-f", fileName))
	}
}

func (s *enterpriseIntegrationGitopsTestSuite) createFleetctlConfig(t *testing.T, user fleet.User) *os.File {
	fleetctlConfig, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	token := s.GetTestToken(user.Email, test.GoodPassword)
	configStr := fmt.Sprintf(
		`
contexts:
  default:
    address: %s
    tls-skip-verify: true
    token: %s
`, s.Server.URL, token,
	)
	_, err = fleetctlConfig.WriteString(configStr)
	require.NoError(t, err)
	return fleetctlConfig
}

func (s *enterpriseIntegrationGitopsTestSuite) createGitOpsUser(t *testing.T) fleet.User {
	user := fleet.User{
		Name:       "GitOps User " + uuid.NewString(),
		Email:      uuid.NewString() + "@example.com",
		GlobalRole: ptr.String(fleet.RoleGitOps),
	}
	require.NoError(t, user.SetPassword(test.GoodPassword, 10, 10))
	_, err := s.DS.NewUser(context.Background(), &user)
	require.NoError(t, err)
	return user
}

// TestDeleteMacOSSetup tests the deletion of macOS setup assets by `fleetctl gitops` command.
func (s *enterpriseIntegrationGitopsTestSuite) TestDeleteMacOSSetup() {
	t := s.T()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(`
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`)
	require.NoError(t, err)

	teamName := uuid.NewString()
	teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = teamFile.WriteString(
		fmt.Sprintf(
			`
controls:
software:
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
`, teamName,
		),
	)
	require.NoError(t, err)

	// Set the required environment variables
	t.Setenv("FLEET_URL", s.Server.URL)

	// Apply configs
	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFile.Name()}))

	// Add bootstrap packages
	require.NoError(t, s.DS.InsertMDMAppleBootstrapPackage(context.Background(), &fleet.MDMAppleBootstrapPackage{
		Name:   "bootstrap.pkg",
		TeamID: 0,
		Bytes:  []byte("bootstrap package"),
		Token:  uuid.NewString(),
		Sha256: []byte("sha256"),
	}, nil))
	team, err := s.DS.TeamByName(context.Background(), teamName)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = s.DS.DeleteTeam(context.Background(), team.ID)
	})
	require.NoError(t, s.DS.InsertMDMAppleBootstrapPackage(context.Background(), &fleet.MDMAppleBootstrapPackage{
		Name:   "bootstrap.pkg",
		TeamID: team.ID,
		Bytes:  []byte("bootstrap package"),
		Token:  uuid.NewString(),
		Sha256: []byte("sha256"),
	}, nil))
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		stmt := "SELECT COUNT(*) FROM mdm_apple_bootstrap_packages WHERE team_id IN (?, ?)"
		var result int
		require.NoError(t, sqlx.GetContext(context.Background(), q, &result, stmt, 0, team.ID))
		assert.Equal(t, 2, result)
		return nil
	})

	// Add enrollment profiles
	_, err = s.DS.SetOrUpdateMDMAppleSetupAssistant(context.Background(), &fleet.MDMAppleSetupAssistant{
		TeamID:  nil,
		Name:    "enrollment_profile.json",
		Profile: []byte(`{"foo":"bar"}`),
	})
	require.NoError(t, err)
	_, err = s.DS.SetOrUpdateMDMAppleSetupAssistant(context.Background(), &fleet.MDMAppleSetupAssistant{
		TeamID:  &team.ID,
		Name:    "enrollment_profile.json",
		Profile: []byte(`{"foo":"bar"}`),
	})
	require.NoError(t, err)
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		stmt := "SELECT COUNT(*) FROM mdm_apple_setup_assistants WHERE global_or_team_id IN (?, ?)"
		var result int
		require.NoError(t, sqlx.GetContext(context.Background(), q, &result, stmt, 0, team.ID))
		assert.Equal(t, 2, result)
		return nil
	})

	// Re-apply configs and expect the macOS setup assets to be cleared
	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFile.Name()}))

	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		stmt := "SELECT COUNT(*) FROM mdm_apple_bootstrap_packages WHERE team_id IN (?, ?)"
		var result int
		require.NoError(t, sqlx.GetContext(context.Background(), q, &result, stmt, 0, team.ID))
		assert.Equal(t, 0, result)
		return nil
	})
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		stmt := "SELECT COUNT(*) FROM mdm_apple_setup_assistants WHERE global_or_team_id IN (?, ?)"
		var result int
		require.NoError(t, sqlx.GetContext(context.Background(), q, &result, stmt, 0, team.ID))
		assert.Equal(t, 0, result)
		return nil
	})
}

// copyGitOpsLib copies testdata/gitops/lib from fleetctlDir to a new directory, so that GitOps files written there can
// reference it.
func copyGitOpsLib(t *testing.T, fleetctlDir string) string {
	dir := t.TempDir()
	lib := filepath.Join("testdata", "gitops", "lib")
	require.NoError(t, os.CopyFS(filepath.Join(dir, lib), os.DirFS(filepath.Join(fleetctlDir, lib))))
	return dir
}

// TestCAIntegrations enables DigiCert, Custom SCEP, and EJBCA CAs via GitOps.
// At the same time, GitOps uploads Apple profiles that use the newly configured CAs.
func (s *enterpriseIntegrationGitopsTestSuite) TestCAIntegrations() {
	t := s.T()
	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	var (
		gotProfileMu sync.Mutex
		gotProfile   bool
	)
	digiCertServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			matches := regexp.MustCompile(`^/mpki/api/v2/profile/([a-zA-Z0-9_-]+)$`).FindStringSubmatch(r.URL.Path)
			if len(matches) != 2 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			profileID := matches[1]

			resp := map[string]string{
				"id":     profileID,
				"name":   "DigiCert",
				"status": "Active",
			}
			err := json.NewEncoder(w).Encode(resp)
			require.NoError(t, err)
			gotProfileMu.Lock()
			gotProfile = profileID == "digicert_profile_id"
			defer gotProfileMu.Unlock()
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(digiCertServer.Close)

	scepServer := scep_server.StartTestSCEPServer(t)

	fakeEJBCA := ejbcatest.New(t, nil)
	t.Setenv("EJBCA_WIFI_CLIENT_P12", fakeEJBCA.ClientP12(t, time.Now().Add(90*24*time.Hour), "p12-password"))
	t.Setenv("EJBCA_WIFI_PASSWORD", "p12-password")
	ejbcaYAML := fmt.Sprintf(`    ejbca:
      - name: EJBCA_WIFI
        url: %s
        client_p12: $EJBCA_WIFI_CLIENT_P12
        password: $EJBCA_WIFI_PASSWORD
        trust_ca_bundle: %q
        certificate_authority_name: %s
        certificate_profile_name: %s
        end_entity_profile_name: %s
        certificate_common_name: ejbca_cn
        certificate_user_principal_names: ["ejbca_upn"]
`, fakeEJBCA.HTTP.URL, fakeEJBCA.ServerPEM, ejbcatest.CAName, ejbcatest.CertProfile, ejbcatest.EndEntityProfile)

	// Get the path to the directory of this test file
	_, currentFile, _, ok := runtime.Caller(0)
	require.True(t, ok, "failed to get runtime caller info")
	dirPath := filepath.Dir(currentFile)
	// Resolve ../../fleetctl relative to the source file directory
	dirPath = filepath.Join(dirPath, "../../fleetctl")
	// Clean and convert to absolute path
	dirPath, err := filepath.Abs(filepath.Clean(dirPath))
	require.NoError(t, err)
	dirPath = copyGitOpsLib(t, dirPath)

	apiToken := "digicert_api_token" // nolint:gosec // G101: Potential hardcoded credentials
	profileID := "digicert_profile_id"
	certCN := "digicert_cn"
	certSeatID := "digicert_seat_id"
	_, err = s.DS.NewCertificateAuthority(t.Context(), &fleet.CertificateAuthority{
		Type:                          string(fleet.CATypeDigiCert),
		Name:                          ptr.String("DigiCert"),
		URL:                           &digiCertServer.URL,
		APIToken:                      &apiToken,
		ProfileID:                     &profileID,
		CertificateCommonName:         &certCN,
		CertificateUserPrincipalNames: &[]string{"digicert_upn"},
		CertificateSeatID:             &certSeatID,
	})
	require.NoError(t, err)
	challenge := "challenge"
	_, err = s.DS.NewCertificateAuthority(t.Context(), &fleet.CertificateAuthority{
		Type:      string(fleet.CATypeCustomSCEPProxy),
		Name:      ptr.String("CustomScepProxy"),
		URL:       &scepServer.URL,
		Challenge: &challenge,
	})
	require.NoError(t, err)

	globalFile, err := os.CreateTemp(dirPath, "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(fmt.Sprintf(
		`
agent_options:
controls:
  apple_settings:
    configuration_profiles:
      - path: %s/testdata/gitops/lib/scep-and-digicert.mobileconfig
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
  certificate_authorities:
    digicert:
      - name: DigiCert
        url: %s
        api_token: digicert_api_token
        profile_id: digicert_profile_id
        certificate_common_name: digicert_cn
        certificate_user_principal_names: ["digicert_upn"]
        certificate_seat_id: digicert_seat_id
    custom_scep_proxy:
      - name: CustomScepProxy
        url: %s
        challenge: challenge
%spolicies:
reports:
`,
		dirPath,
		digiCertServer.URL,
		scepServer.URL+"/scep",
		ejbcaYAML,
	))
	require.NoError(t, err)

	// Set the required environment variables
	t.Setenv("FLEET_URL", s.Server.URL)

	// Apply configs
	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name()}))

	groupedCAs, err := s.DS.GetGroupedCertificateAuthorities(t.Context(), false)
	require.NoError(t, err)

	// check digicert
	require.Len(t, groupedCAs.DigiCert, 1)
	digicertCA := groupedCAs.DigiCert[0]
	require.Equal(t, "DigiCert", digicertCA.Name)
	require.Equal(t, digiCertServer.URL, digicertCA.URL)
	require.Equal(t, fleet.MaskedPassword, digicertCA.APIToken)
	require.Equal(t, "digicert_profile_id", digicertCA.ProfileID)
	require.Equal(t, "digicert_cn", digicertCA.CertificateCommonName)
	require.Equal(t, []string{"digicert_upn"}, digicertCA.CertificateUserPrincipalNames)
	require.Equal(t, "digicert_seat_id", digicertCA.CertificateSeatID)
	gotProfileMu.Lock()
	require.False(t, gotProfile) // external digicert service was NOT called because stored config was not modified
	gotProfileMu.Unlock()

	// check custom SCEP proxy
	require.Len(t, groupedCAs.CustomScepProxy, 1)
	customSCEPProxyCA := groupedCAs.CustomScepProxy[0]
	require.Equal(t, "CustomScepProxy", customSCEPProxyCA.Name)
	require.Equal(t, scepServer.URL+"/scep", customSCEPProxyCA.URL)
	require.Equal(t, fleet.MaskedPassword, customSCEPProxyCA.Challenge)

	// check EJBCA, which was added and whose client certificate and key were read out of the PKCS#12
	require.Len(t, groupedCAs.EJBCA, 1)
	ejbcaCA := groupedCAs.EJBCA[0]
	require.Equal(t, "EJBCA_WIFI", ejbcaCA.Name)
	require.Contains(t, ejbcaCA.MTLSCertPEM, "BEGIN CERTIFICATE")
	ejbcaRequests := len(fakeEJBCA.Requests())
	require.NotZero(t, ejbcaRequests)

	profiles, _, err := s.DS.ListMDMConfigProfiles(context.Background(), nil, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
	require.NoError(t, err)
	assert.Len(t, profiles, 1)

	// now modify the stored config and confirm that external digicert service is called
	_, err = globalFile.WriteString(fmt.Sprintf(
		`
agent_options:
controls:
  apple_settings:
    configuration_profiles:
      - path: %s/testdata/gitops/lib/scep-and-digicert.mobileconfig
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
  certificate_authorities:
    digicert:
      - name: DigiCert
        url: %s
        api_token: digicert_api_token
        profile_id: digicert_profile_id
        certificate_common_name: digicert_cn
        certificate_user_principal_names: [%q]
        certificate_seat_id: digicert_seat_id
    custom_scep_proxy:
      - name: CustomScepProxy
        url: %s
        challenge: challenge
%spolicies:
reports:
`,
		dirPath,
		digiCertServer.URL,
		"digicert_upn_2", // minor modification to stored config so gitops run is not a no-op and triggers call to external digicert service
		scepServer.URL+"/scep",
		ejbcaYAML,
	))
	require.NoError(t, err)

	// Apply configs
	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name()}))

	groupedCAs, err = s.DS.GetGroupedCertificateAuthorities(t.Context(), false)
	require.NoError(t, err)

	// check digicert
	require.Len(t, groupedCAs.DigiCert, 1)
	digicertCA = groupedCAs.DigiCert[0]
	require.Equal(t, "DigiCert", digicertCA.Name)
	require.Equal(t, digiCertServer.URL, digicertCA.URL)
	require.Equal(t, fleet.MaskedPassword, digicertCA.APIToken)
	require.Equal(t, "digicert_profile_id", digicertCA.ProfileID)
	require.Equal(t, "digicert_cn", digicertCA.CertificateCommonName)
	require.Equal(t, []string{"digicert_upn_2"}, digicertCA.CertificateUserPrincipalNames)
	require.Equal(t, "digicert_seat_id", digicertCA.CertificateSeatID)
	gotProfileMu.Lock()
	require.True(t, gotProfile) // external digicert service was called because stored config was modified
	gotProfileMu.Unlock()
	require.Len(t, fakeEJBCA.Requests(), ejbcaRequests) // EJBCA was NOT called because its stored config was not modified

	// A CA that changes type and keeps its name is replaced, even though GitOps applies the deletes later, because an EJBCA CA can't
	// share its name with a CA of another type.
	_, err = globalFile.WriteString(fmt.Sprintf(
		`
agent_options:
controls:
  apple_settings:
    configuration_profiles:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
  certificate_authorities:
    custom_scep_proxy:
      - name: EJBCA_WIFI
        url: %s
        challenge: challenge
policies:
reports:
`,
		scepServer.URL+"/scep",
	))
	require.NoError(t, err)

	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name()}))

	groupedCAs, err = s.DS.GetGroupedCertificateAuthorities(t.Context(), false)
	require.NoError(t, err)
	assert.Empty(t, groupedCAs.EJBCA)
	require.Len(t, groupedCAs.CustomScepProxy, 1)
	assert.Equal(t, "EJBCA_WIFI", groupedCAs.CustomScepProxy[0].Name)

	// Now test that we can clear the configs
	_, err = globalFile.WriteString(`
agent_options:
controls:
  apple_settings:
    configuration_profiles:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`)
	require.NoError(t, err)

	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name()}))

	groupedCAs, err = s.DS.GetGroupedCertificateAuthorities(t.Context(), true)
	require.NoError(t, err)
	assert.Empty(t, groupedCAs.DigiCert)
	assert.Empty(t, groupedCAs.CustomScepProxy)
	assert.Empty(t, groupedCAs.EJBCA)
}

// TestDeleteCAWithCertificateTemplates tests the GitOps ordering when deleting a certificate
// authority that is referenced by certificate templates on a team.
func (s *enterpriseIntegrationGitopsTestSuite) TestDeleteCAWithCertificateTemplates() {
	t := s.T()
	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	scepServer := scep_server.StartTestSCEPServer(t)

	t.Setenv("FLEET_URL", s.Server.URL)

	// Step 1: Create a CA and a team with a certificate template referencing it via GitOps.
	globalFileWithCA := s.writeConfigFile(t, fmt.Sprintf(`
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
  certificate_authorities:
    custom_scep_proxy:
      - name: TestSCEP
        url: %s
        challenge: challenge
policies:
reports:
`, scepServer.URL+"/scep"))

	teamFileWithCert := s.writeConfigFile(t, `
name: CA Test Team
controls:
  android_settings:
    certificates:
      - name: TestCert
        certificate_authority_name: TestSCEP
        subject_name: "CN=test,O=Fleet"
settings:
  secrets:
    - secret: ca_test_team_secret
agent_options:
policies:
reports:
software:
`)

	// Apply both files to create the CA, team, and certificate template.
	out := fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(),
		"-f", globalFileWithCA, "-f", teamFileWithCert,
	})
	require.Contains(t, out, `[+] added certificate authority "TestSCEP" (custom_scep_proxy)`)

	// Verify the CA was created via GitOps.
	groupedCAs, err := s.DS.GetGroupedCertificateAuthorities(t.Context(), false)
	require.NoError(t, err)
	require.Len(t, groupedCAs.CustomScepProxy, 1)
	require.Equal(t, "TestSCEP", groupedCAs.CustomScepProxy[0].Name)

	// Verify the team was created and the certificate template exists.
	teams, err := s.DS.ListTeams(t.Context(), fleet.TeamFilter{User: test.UserAdmin}, fleet.ListOptions{})
	require.NoError(t, err)
	var teamID uint
	for _, tm := range teams {
		if tm.Name == "CA Test Team" {
			teamID = tm.ID
			break
		}
	}
	require.NotZero(t, teamID, "team 'CA Test Team' should exist")

	certTemplates, _, err := s.DS.GetCertificateTemplatesByTeamID(t.Context(), teamID, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, certTemplates, 1)
	require.Equal(t, "TestCert", certTemplates[0].Name)

	// Step 2: Run gitops removing the CA but WITHOUT the team file.
	// This should fail because the team's certificate templates still reference the CA.
	globalFileWithoutCA := s.writeConfigFile(t, `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`)

	_, err = fleetctltest.RunAppNoChecks([]string{
		"gitops", "--config", fleetctlConfig.Name(),
		"-f", globalFileWithoutCA,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), fleet.DeleteCAReferencedByTemplatesErrMsg)

	// Verify CA and certificate template still exist.
	groupedCAs, err = s.DS.GetGroupedCertificateAuthorities(t.Context(), false)
	require.NoError(t, err)
	require.Len(t, groupedCAs.CustomScepProxy, 1)

	certTemplates, _, err = s.DS.GetCertificateTemplatesByTeamID(t.Context(), teamID, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, certTemplates, 1)

	// Step 3: Run gitops removing BOTH the CA and the certificate template.
	// This should succeed because the postOp ordering ensures certificate templates
	// are deleted before the CA.
	teamFileWithoutCert := s.writeConfigFile(t, `
name: CA Test Team
controls:
settings:
  secrets:
    - secret: ca_test_team_secret
agent_options:
policies:
reports:
software:
`)

	// A dry run lists the delete, which a real run defers until the fleets are applied, and changes nothing.
	out = fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(),
		"-f", globalFileWithoutCA, "-f", teamFileWithoutCert, "--dry-run",
	})
	require.Contains(t, out, `[-] would've deleted certificate authority "TestSCEP" (custom_scep_proxy)`)
	groupedCAs, err = s.DS.GetGroupedCertificateAuthorities(t.Context(), false)
	require.NoError(t, err)
	require.Len(t, groupedCAs.CustomScepProxy, 1)

	out = fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(),
		"-f", globalFileWithoutCA, "-f", teamFileWithoutCert,
	})
	require.Equal(t, 1, strings.Count(out, `[-] deleted certificate authority "TestSCEP" (custom_scep_proxy)`))
	require.Equal(t, 1, strings.Count(out, "certificate authority \""))

	// Verify CA and certificate template are deleted.
	groupedCAs, err = s.DS.GetGroupedCertificateAuthorities(t.Context(), false)
	require.NoError(t, err)
	assert.Empty(t, groupedCAs.CustomScepProxy)

	certTemplates, _, err = s.DS.GetCertificateTemplatesByTeamID(t.Context(), teamID, fleet.ListOptions{})
	require.NoError(t, err)
	assert.Empty(t, certTemplates)
}

// TestReplaceCAUsedByCertificateTemplates changes the type of a custom SCEP CA that a certificate template uses, keeping its name. A
// template can only use a custom SCEP CA, so the same run moves the template to another one.
func (s *enterpriseIntegrationGitopsTestSuite) TestReplaceCAUsedByCertificateTemplates() {
	t := s.T()
	ctx := t.Context()
	fleetctlConfig := s.createFleetctlConfig(t, s.createGitOpsUser(t))
	scepURL := scep_server.StartTestSCEPServer(t).URL + "/scep"
	digiCertServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		profileID := strings.TrimPrefix(r.URL.Path, "/mpki/api/v2/profile/")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"id": profileID, "name": "DigiCert", "status": "Active"})
	}))
	t.Cleanup(digiCertServer.Close)
	t.Setenv("FLEET_URL", s.Server.URL)

	scepCA := func(name string) string {
		return fmt.Sprintf("      - name: %s\n        url: %s\n        challenge: challenge\n", name, scepURL)
	}
	// apply runs GitOps with the given CAs and a fleet certificate template that uses templateCA, and returns the output.
	apply := func(certificateAuthorities, templateCA string, flags ...string) string {
		globalFile := s.writeConfigFile(t, fmt.Sprintf(`
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
  certificate_authorities:
%spolicies:
reports:
`, certificateAuthorities))
		teamFile := s.writeConfigFile(t, fmt.Sprintf(`
name: CA Replace Team
controls:
  android_settings:
    certificates:
      - name: TestCert
        certificate_authority_name: %s
        subject_name: "CN=test,O=Fleet"
settings:
  secrets:
    - secret: ca_replace_team_secret
agent_options:
policies:
reports:
software:
`, templateCA))
		return fleetctltest.RunAppForTest(t, append([]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", teamFile}, flags...))
	}
	templateCAName := func() string {
		team, err := s.DS.TeamByName(ctx, "CA Replace Team")
		require.NoError(t, err)
		templates, _, err := s.DS.GetCertificateTemplatesByTeamID(ctx, team.ID, fleet.ListOptions{})
		require.NoError(t, err)
		require.Len(t, templates, 1)
		return templates[0].CertificateAuthorityName
	}

	apply("    custom_scep_proxy:\n"+scepCA("WIFI")+scepCA("OTHER"), "WIFI")
	require.Equal(t, "WIFI", templateCAName())

	var (
		mu     sync.Mutex
		edited []string
	)
	prev := s.activityMock.NewActivityFunc
	s.activityMock.NewActivityFunc = func(ctx context.Context, u *activity_api.User, a activity_api.ActivityDetails) error {
		if edit, ok := a.(*fleet.ActivityTypeEditedAndroidCertificate); ok {
			mu.Lock()
			edited = append(edited, ptr.ValOrZero(edit.TeamName))
			mu.Unlock()
		}
		if prev != nil {
			return prev(ctx, u, a)
		}
		return nil
	}
	t.Cleanup(func() { s.activityMock.NewActivityFunc = prev })

	// WIFI becomes a DigiCert CA. The custom SCEP CA has to be deleted before its name can be taken, which takes its template with it, and
	// then the fleet config adds the template back on the other CA. Each pass records an edit of the fleet's certificates.
	moved := fmt.Sprintf(`    digicert:
      - name: WIFI
        url: %s
        api_token: digicert_api_token
        profile_id: digicert_profile_id
        certificate_common_name: digicert_cn
        certificate_user_principal_names: ["digicert_upn"]
        certificate_seat_id: digicert_seat_id
    custom_scep_proxy:
`, digiCertServer.URL) + scepCA("OTHER")
	// The dry run says that the custom SCEP CA would be deleted, and changes nothing.
	out := apply(moved, "OTHER", "--dry-run")
	require.Contains(t, out, `[-] would've deleted certificate authority "WIFI" (custom_scep_proxy)`)
	require.Contains(t, out, `[+] would've added certificate authority "WIFI" (digicert)`)
	require.Equal(t, "WIFI", templateCAName())
	// The real run deletes the custom SCEP CA in its first pass, so its later pass for the deletes doesn't list it again.
	out = apply(moved, "OTHER")
	require.Equal(t, 1, strings.Count(out, `[-] deleted certificate authority "WIFI" (custom_scep_proxy)`))
	require.Equal(t, 1, strings.Count(out, `[+] added certificate authority "WIFI" (digicert)`))
	require.Equal(t, 2, strings.Count(out, "certificate authority \""))
	groupedCAs, err := s.DS.GetGroupedCertificateAuthorities(ctx, false)
	require.NoError(t, err)
	require.Len(t, groupedCAs.DigiCert, 1)
	require.Equal(t, "WIFI", groupedCAs.DigiCert[0].Name)
	require.Len(t, groupedCAs.CustomScepProxy, 1)
	require.Equal(t, "OTHER", groupedCAs.CustomScepProxy[0].Name)
	require.Equal(t, "OTHER", templateCAName())
	func() {
		mu.Lock()
		defer mu.Unlock()
		require.Equal(t, []string{"CA Replace Team", "CA Replace Team"}, edited)
	}()

	// Applying the same CAs again lists no CA change.
	out = apply(moved, "OTHER")
	require.NotContains(t, out, "certificate authority \"")
}

// TestDryRunCertificateAuthorityAddedInSameRun checks that a dry run accepts profiles and Android certificates that use a CA added
// in the same run, which the dry run doesn't save, and still rejects ones that name a CA the run doesn't have.
func (s *enterpriseIntegrationGitopsTestSuite) TestDryRunCertificateAuthorityAddedInSameRun() {
	t := s.T()
	fleetctlConfig := s.createFleetctlConfig(t, s.createGitOpsUser(t))
	scepURL := scep_server.StartTestSCEPServer(t).URL + "/scep"
	t.Setenv("FLEET_URL", s.Server.URL)

	profileDir := t.TempDir()
	scepTemplate, err := os.ReadFile("../../../../server/service/testdata/profiles/custom-scep.mobileconfig")
	require.NoError(t, err)
	// scepProfile writes a custom SCEP profile that uses the named CA and returns its path.
	scepProfile := func(name, caName string) string {
		p := filepath.Join(profileDir, name+".mobileconfig")
		contents := fmt.Sprintf(string(scepTemplate), caName, caName, name, "com.fleetdm.test."+name, uuid.NewString())
		require.NoError(t, os.WriteFile(p, []byte(contents), 0o600))
		return p
	}
	// appleProfile and androidCertificate return controls that use the named CA.
	appleProfile := func(name, caName string) string {
		return "  apple_settings:\n    configuration_profiles:\n      - path: " + scepProfile(name, caName) + "\n"
	}
	androidCertificate := func(caName string) string {
		return "  android_settings:\n    certificates:\n      - name: TestCert\n        certificate_authority_name: " + caName +
			"\n        subject_name: CN=test\n"
	}
	// gitops runs default.yml, which adds the NEW_SCEP CA when addCA is set, and a fleet file, each with the controls given.
	gitops := func(addCA bool, globalControls, fleetControls string, flags ...string) (string, error) {
		var cas string
		if addCA {
			cas = fmt.Sprintf("  certificate_authorities:\n    custom_scep_proxy:\n      - name: NEW_SCEP\n        url: %s\n        challenge: challenge\n", scepURL)
		}
		globalFile := s.writeConfigFile(t, fmt.Sprintf(`
agent_options:
controls:
%sorg_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
%spolicies:
reports:
`, globalControls, cas))
		fleetFile := s.writeConfigFile(t, fmt.Sprintf(`
name: CA Dry Run Fleet
controls:
%ssettings:
  secrets:
    - secret: ca_dry_run_fleet_secret
agent_options:
policies:
reports:
software:
`, fleetControls))
		out, err := fleetctltest.RunAppNoChecks(append([]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", fleetFile}, flags...))
		return out.String(), err
	}

	notExist := "Fleet variable $FLEET_VAR_CUSTOM_SCEP_CHALLENGE_TYPO_SCEP does not exist."
	certNotFound := `certificate authority "TYPO_SCEP" not found for certificate "TestCert"`
	globalProfile := appleProfile("GlobalSCEP", "NEW_SCEP")
	usesNewCA := appleProfile("FleetSCEP", "NEW_SCEP") + androidCertificate("NEW_SCEP")
	// Before the fleet exists, only fleetctl checks its profiles and certificates.
	_, err = gitops(true, globalProfile, usesNewCA, "--dry-run")
	require.NoError(t, err)
	_, err = gitops(true, globalProfile, appleProfile("FleetTypo", "TYPO_SCEP"), "--dry-run")
	require.ErrorContains(t, err, notExist)
	_, err = gitops(true, globalProfile, androidCertificate("TYPO_SCEP"), "--dry-run")
	require.ErrorContains(t, err, certNotFound)

	_, err = gitops(false, "", "")
	require.NoError(t, err)

	out, err := gitops(true, globalProfile, usesNewCA, "--dry-run")
	require.NoError(t, err)
	require.Contains(t, out, `[+] would've added certificate authority "NEW_SCEP" (custom_scep_proxy)`)
	require.Contains(t, out, "[+] would've applied 1 Android certificate")
	groupedCAs, err := s.DS.GetGroupedCertificateAuthorities(t.Context(), false)
	require.NoError(t, err)
	require.Empty(t, groupedCAs.CustomScepProxy)

	_, err = gitops(true, globalProfile, appleProfile("FleetTypo", "TYPO_SCEP"), "--dry-run")
	require.ErrorContains(t, err, notExist)
}

func (s *enterpriseIntegrationGitopsTestSuite) writeConfigFile(t *testing.T, content string) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = f.WriteString(content)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	return f.Name()
}

// TestUnsetConfigurationProfileLabels tests the removal of labels associated with a
// configuration profile via gitops.
func (s *enterpriseIntegrationGitopsTestSuite) TestUnsetConfigurationProfileLabels() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	profileFile, err := os.CreateTemp(t.TempDir(), "*.mobileconfig")
	require.NoError(t, err)
	_, err = profileFile.WriteString(test.GenerateMDMAppleProfile("test", "test", uuid.NewString()))
	require.NoError(t, err)
	err = profileFile.Close()
	require.NoError(t, err)

	const (
		globalTemplate = `
agent_options:
labels:
  - name: Label1
    query: select 1
    platform: linux
controls:
  apple_settings:
    configuration_profiles:
      - path: %s
%s
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`
		withLabelsIncludeAny = `
        labels_include_any:
          - Label1
`
		emptyLabelsIncludeAny = `
        labels_include_any:
`
		teamTemplate = `
controls:
  apple_settings:
    configuration_profiles:
      - path: %s
%s
software:
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
`
		withLabelsIncludeAll = `
        labels_include_all:
          - Label1
`
	)

	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(fmt.Sprintf(globalTemplate, profileFile.Name(), withLabelsIncludeAny))
	require.NoError(t, err)
	err = globalFile.Close()
	require.NoError(t, err)

	teamName := uuid.NewString()
	teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = teamFile.WriteString(fmt.Sprintf(teamTemplate, profileFile.Name(), withLabelsIncludeAll, teamName))
	require.NoError(t, err)
	err = teamFile.Close()
	require.NoError(t, err)

	// Set the required environment variables
	t.Setenv("FLEET_URL", s.Server.URL)

	// Apply configs
	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFile.Name()}))

	// get the team ID
	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)

	// the custom setting is scoped by the label for no team
	profs, _, err := s.DS.ListMDMConfigProfiles(ctx, nil, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, profs, 1)
	require.Len(t, profs[0].LabelsIncludeAny, 1)
	require.Equal(t, "Label1", profs[0].LabelsIncludeAny[0].LabelName)

	// the custom setting is scoped by the label for team
	profs, _, err = s.DS.ListMDMConfigProfiles(ctx, &team.ID, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, profs, 1)
	require.Len(t, profs[0].LabelsIncludeAll, 1)
	require.Equal(t, "Label1", profs[0].LabelsIncludeAll[0].LabelName)

	// remove the label conditions
	err = os.WriteFile(globalFile.Name(), []byte(fmt.Sprintf(globalTemplate, profileFile.Name(), emptyLabelsIncludeAny)), 0o644)
	require.NoError(t, err)
	err = os.WriteFile(teamFile.Name(), []byte(fmt.Sprintf(teamTemplate, profileFile.Name(), "", teamName)), 0o644)
	require.NoError(t, err)

	// Apply configs
	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFile.Name()}))

	// the custom setting is not scoped by label anymore
	profs, _, err = s.DS.ListMDMConfigProfiles(ctx, nil, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, profs, 1)
	require.Len(t, profs[0].LabelsIncludeAny, 0)

	profs, _, err = s.DS.ListMDMConfigProfiles(ctx, &team.ID, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, profs, 1)
	require.Len(t, profs[0].LabelsIncludeAll, 0)
}

// A label moved between the global level and a fleet takes the fleet's profile references with it in the same run,
// so the label left behind can be deleted at the end of that run.
func (s *enterpriseIntegrationGitopsTestSuite) TestGitOpsLabelMoveWithProfileReference() {
	t := s.T()
	ctx := t.Context()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)
	t.Setenv("FLEET_URL", s.Server.URL)

	dir := t.TempDir()
	profilePath := filepath.Join(dir, "moving.mobileconfig")
	require.NoError(t, os.WriteFile(profilePath, []byte(test.GenerateMDMAppleProfile("moving", "moving", uuid.NewString())), 0o644))

	labelName := "moving-" + uuid.NewString()
	teamName := "moving-" + uuid.NewString()
	label := fmt.Sprintf("labels:\n  - name: %s\n    query: select 1\n", labelName)
	const noLabels = "labels:\n"
	const globalTemplate = `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
%s`
	const teamTemplate = `
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
controls:
  apple_settings:
    configuration_profiles:
      - path: %s
        labels_include_any:
          - %s
software:
reports:
policies:
agent_options:
%s`
	globalFile := filepath.Join(dir, "default.yml")
	teamFile := filepath.Join(dir, "team.yml")
	run := func(globalLabels, teamLabels string) {
		require.NoError(t, os.WriteFile(globalFile, fmt.Appendf(nil, globalTemplate, globalLabels), 0o644))
		require.NoError(t, os.WriteFile(teamFile, fmt.Appendf(nil, teamTemplate, teamName, profilePath, labelName, teamLabels), 0o644))
		s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", teamFile}))
	}
	profileLabelFleet := func(teamID uint) *uint {
		profs, _, err := s.DS.ListMDMConfigProfiles(ctx, &teamID, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
		require.NoError(t, err)
		require.Len(t, profs, 1)
		require.Len(t, profs[0].LabelsIncludeAny, 1)
		lbl, _, err := s.DS.Label(ctx, profs[0].LabelsIncludeAny[0].LabelID, fleet.TeamFilter{User: test.UserAdmin})
		require.NoError(t, err)
		require.Equal(t, labelName, lbl.Name)
		return lbl.TeamID
	}
	requireNoSetAsideLabels := func() {
		for name := range labelTeamIDResult(t, s, ctx) {
			require.False(t, strings.HasPrefix(name, labelName+"__team_"), name)
		}
	}

	run(label, noLabels)
	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)
	require.Nil(t, profileLabelFleet(team.ID))

	run(noLabels, label)
	require.Equal(t, &team.ID, profileLabelFleet(team.ID))
	requireNoSetAsideLabels()

	run(label, noLabels)
	require.Nil(t, profileLabelFleet(team.ID))
	requireNoSetAsideLabels()
}

func (s *enterpriseIntegrationGitopsTestSuite) TestConfigurationProfileSelfServiceHidden() {
	t := s.T()
	ctx := t.Context()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)
	t.Setenv("FLEET_URL", s.Server.URL)

	dir := t.TempDir()
	ssPath := filepath.Join(dir, "ss.mobileconfig")
	require.NoError(t, os.WriteFile(ssPath, []byte(test.GenerateMDMAppleProfile("com.example.ss", "SelfService", uuid.NewString())), 0o644))
	hiddenPath := filepath.Join(dir, "hidden.mobileconfig")
	require.NoError(t, os.WriteFile(hiddenPath, []byte(test.GenerateMDMAppleProfile("com.example.hidden", "Hidden", uuid.NewString())), 0o644))

	const teamTemplate = `
controls:
  apple_settings:
    configuration_profiles:
      - path: %s
        self_service: true
      - path: %s
%s
software:
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"%s"}]
`
	teamName := uuid.NewString()
	teamFile := filepath.Join(dir, "team.yml")
	writeTeam := func(secondFlags string) {
		require.NoError(t, os.WriteFile(teamFile, fmt.Appendf(nil, teamTemplate, ssPath, hiddenPath, secondFlags, teamName, uuid.NewString()), 0o644))
	}

	var (
		mu     sync.Mutex
		edited int
	)
	prev := s.activityMock.NewActivityFunc
	s.activityMock.NewActivityFunc = func(ctx context.Context, u *activity_api.User, a activity_api.ActivityDetails) error {
		if _, ok := a.(*fleet.ActivityTypeEditedMacosProfile); ok {
			mu.Lock()
			edited++
			mu.Unlock()
		}
		if prev != nil {
			return prev(ctx, u, a)
		}
		return nil
	}
	t.Cleanup(func() { s.activityMock.NewActivityFunc = prev })
	takeEdited := func() int {
		mu.Lock()
		defer mu.Unlock()
		n := edited
		edited = 0
		return n
	}

	flags := func(teamID uint) map[string][2]bool {
		profs, _, err := s.DS.ListMDMConfigProfiles(ctx, &teamID, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
		require.NoError(t, err)
		got := make(map[string][2]bool, len(profs))
		for _, p := range profs {
			got[p.Name] = [2]bool{p.SelfService, p.Hidden}
		}
		return got
	}

	writeTeam("        hidden: true")
	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", teamFile, "--dry-run"}))
	_, err := s.DS.TeamByName(ctx, teamName)
	require.True(t, fleet.IsNotFound(err), "dry run must not write")

	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", teamFile}))
	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)
	require.Equal(t, map[string][2]bool{"SelfService": {true, false}, "Hidden": {false, true}}, flags(team.ID))
	takeEdited()

	// A host has the hidden profile installed, so flipping it to self-service seeds its opt-in.
	hostUUID := uuid.NewString()
	profs, _, err := s.DS.ListMDMConfigProfiles(ctx, &team.ID, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
	require.NoError(t, err)
	var hiddenUUID string
	for _, p := range profs {
		if p.Name == "Hidden" {
			hiddenUUID = p.ProfileUUID
		}
	}
	require.NotEmpty(t, hiddenUUID)
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_apple_profiles
			(host_uuid, profile_uuid, profile_identifier, profile_name, checksum, command_uuid, status, operation_type)
			VALUES (?, ?, 'com.example.hidden', 'Hidden', UNHEX(MD5('x')), ?, ?, ?)`,
			hostUUID, hiddenUUID, uuid.NewString(), fleet.MDMDeliveryVerified, fleet.MDMOperationTypeInstall)
		return err
	})
	optedIn := func() bool {
		var n int
		mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &n, `SELECT COUNT(*) FROM host_mdm_profile_opt_ins WHERE host_uuid = ? AND profile_uuid = ?`, hostUUID, hiddenUUID)
		})
		return n == 1
	}

	// Re-applying the same config is a no-op.
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", teamFile}))
	require.Zero(t, takeEdited())

	// hidden and self_service together are rejected before anything is written.
	writeTeam("        hidden: true\n        self_service: true")
	_, err = fleetctltest.RunAppNoChecks([]string{"gitops", "--config", fleetctlConfig.Name(), "-f", teamFile, "--dry-run"})
	require.ErrorContains(t, err, "hidden requires self_service to be false")

	// Changing only self_service is a change and seeds opt-ins for installed hosts.
	writeTeam("        self_service: true")
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", teamFile}))
	require.Equal(t, map[string][2]bool{"SelfService": {true, false}, "Hidden": {true, false}}, flags(team.ID))
	require.Equal(t, 1, takeEdited())
	require.True(t, optedIn())
}

// TestUnsetSoftwareInstallerLabels tests the removal of labels associated with a
// software installer via gitops.
func (s *enterpriseIntegrationGitopsTestSuite) TestUnsetSoftwareInstallerLabels() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	const (
		globalTemplate = `
agent_options:
labels:
  - name: Label1
    query: select 1
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`

		noTeamTemplate = `name: Unassigned
controls:
policies:
software:
  packages:
    - url: ${SOFTWARE_INSTALLER_URL}/ruby.deb
%s
`
		withLabelsIncludeAny = `
      labels_include_any:
        - Label1
`
		emptyLabelsIncludeAny = `
      labels_include_any:
`
		withLabelsIncludeAll = `
      labels_include_all:
        - Label1
`
		teamTemplate = `
controls:
software:
  packages:
    - url: ${SOFTWARE_INSTALLER_URL}/ruby.deb
%s
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
`
		withLabelsExcludeAny = `
      labels_exclude_any:
        - Label1
`
	)

	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(globalTemplate)
	require.NoError(t, err)
	err = globalFile.Close()
	require.NoError(t, err)

	noTeamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = noTeamFile.WriteString(fmt.Sprintf(noTeamTemplate, withLabelsIncludeAny))
	require.NoError(t, err)
	err = noTeamFile.Close()
	require.NoError(t, err)
	noTeamFilePath := filepath.Join(filepath.Dir(noTeamFile.Name()), "unassigned.yml")
	err = os.Rename(noTeamFile.Name(), noTeamFilePath)
	require.NoError(t, err)

	teamName := uuid.NewString()
	teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = teamFile.WriteString(fmt.Sprintf(teamTemplate, withLabelsExcludeAny, teamName))
	require.NoError(t, err)
	err = teamFile.Close()
	require.NoError(t, err)

	// Set the required environment variables
	t.Setenv("FLEET_URL", s.Server.URL)
	testing_utils.StartSoftwareInstallerServer(t)

	// Apply configs
	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath, "-f", teamFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath, "-f", teamFile.Name()}))

	// get the team ID
	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)

	// the installer is scoped by the label for no team
	titles, _, _, err := s.DS.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{AvailableForInstall: true, TeamID: ptr.Uint(0)},
		fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)
	require.Len(t, titles, 1)
	require.NotNil(t, titles[0].SoftwarePackage)
	noTeamTitleID := titles[0].ID
	meta, err := s.DS.GetSoftwareInstallerMetadataByTeamAndTitleID(ctx, nil, noTeamTitleID, false)
	require.NoError(t, err)
	require.Len(t, meta.LabelsIncludeAny, 1)
	require.Equal(t, "Label1", meta.LabelsIncludeAny[0].LabelName)

	// the installer is scoped by the label for team
	titles, _, _, err = s.DS.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{TeamID: &team.ID}, fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)
	require.Len(t, titles, 1)
	require.NotNil(t, titles[0].SoftwarePackage)
	teamTitleID := titles[0].ID
	meta, err = s.DS.GetSoftwareInstallerMetadataByTeamAndTitleID(ctx, &team.ID, teamTitleID, false)
	require.NoError(t, err)
	require.Len(t, meta.LabelsExcludeAny, 1)
	require.Equal(t, "Label1", meta.LabelsExcludeAny[0].LabelName)

	// switch both to labels_include_all
	err = os.WriteFile(noTeamFilePath, fmt.Appendf(nil, noTeamTemplate, withLabelsIncludeAll), 0o644)
	require.NoError(t, err)
	err = os.WriteFile(teamFile.Name(), fmt.Appendf(nil, teamTemplate, withLabelsIncludeAll, teamName), 0o644)
	require.NoError(t, err)

	// Apply configs
	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t,
		[]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath, "-f", teamFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t,
		[]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath, "-f", teamFile.Name()}))

	// the installer is now scoped by labels_include_all for no team
	meta, err = s.DS.GetSoftwareInstallerMetadataByTeamAndTitleID(ctx, nil, noTeamTitleID, false)
	require.NoError(t, err)
	require.Empty(t, meta.LabelsIncludeAny)
	require.Empty(t, meta.LabelsExcludeAny)
	require.Len(t, meta.LabelsIncludeAll, 1)
	require.Equal(t, "Label1", meta.LabelsIncludeAll[0].LabelName)

	// the installer is now scoped by labels_include_all for team
	meta, err = s.DS.GetSoftwareInstallerMetadataByTeamAndTitleID(ctx, &team.ID, teamTitleID, false)
	require.NoError(t, err)
	require.Empty(t, meta.LabelsIncludeAny)
	require.Empty(t, meta.LabelsExcludeAny)
	require.Len(t, meta.LabelsIncludeAll, 1)
	require.Equal(t, "Label1", meta.LabelsIncludeAll[0].LabelName)

	// remove the label conditions
	err = os.WriteFile(noTeamFilePath, []byte(fmt.Sprintf(noTeamTemplate, emptyLabelsIncludeAny)), 0o644)
	require.NoError(t, err)
	err = os.WriteFile(teamFile.Name(), []byte(fmt.Sprintf(teamTemplate, "", teamName)), 0o644)
	require.NoError(t, err)

	// Apply configs
	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t,
		[]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath, "-f", teamFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t,
		[]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath, "-f", teamFile.Name()}))

	// the installer is not scoped by label anymore
	meta, err = s.DS.GetSoftwareInstallerMetadataByTeamAndTitleID(ctx, nil, noTeamTitleID, false)
	require.NoError(t, err)
	require.NotNil(t, meta.TitleID)
	require.Equal(t, noTeamTitleID, *meta.TitleID)
	require.Len(t, meta.LabelsExcludeAny, 0)
	require.Len(t, meta.LabelsIncludeAny, 0)
	require.Len(t, meta.LabelsIncludeAll, 0)

	meta, err = s.DS.GetSoftwareInstallerMetadataByTeamAndTitleID(ctx, &team.ID, teamTitleID, false)
	require.NoError(t, err)
	require.NotNil(t, meta.TitleID)
	require.Equal(t, teamTitleID, *meta.TitleID)
	require.Len(t, meta.LabelsExcludeAny, 0)
	require.Len(t, meta.LabelsIncludeAny, 0)
	require.Len(t, meta.LabelsIncludeAll, 0)
}

func (s *enterpriseIntegrationGitopsTestSuite) TestDeletingNoTeamYAML() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	// Set the required environment variables
	t.Setenv("FLEET_URL", s.Server.URL)

	// global file setup
	const (
		globalTemplate = `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`
	)

	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(globalTemplate)
	require.NoError(t, err)
	err = globalFile.Close()
	require.NoError(t, err)

	// setup script
	const testScriptTemplate = `echo "Hello, world!"`

	scriptFile, err := os.CreateTemp(t.TempDir(), "*.sh")
	require.NoError(t, err)
	_, err = scriptFile.WriteString(testScriptTemplate)
	require.NoError(t, err)
	err = scriptFile.Close()
	require.NoError(t, err)

	// no team file setup
	const (
		noTeamTemplate = `name: Unassigned
policies:
controls:
  setup_experience:
    macos_script: %s
software:
`
	)

	noTeamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = noTeamFile.WriteString(fmt.Sprintf(noTeamTemplate, scriptFile.Name()))
	require.NoError(t, err)
	err = noTeamFile.Close()
	require.NoError(t, err)
	noTeamFilePath := filepath.Join(filepath.Dir(noTeamFile.Name()), "unassigned.yml")
	err = os.Rename(noTeamFile.Name(), noTeamFilePath)
	require.NoError(t, err)

	s.assertDryRunOutputWithDeprecation(t, fleetctltest.RunAppForTest(t,
		[]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath, "--dry-run"}), true)
	s.assertRealRunOutputWithDeprecation(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath}), true)

	// Check script existence
	_, err = s.DS.GetSetupExperienceScript(ctx, nil)
	require.NoError(t, err)

	_ = fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "--dry-run"})
	_ = fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name()})

	// Check script does not exist
	_, err = s.DS.GetSetupExperienceScript(ctx, nil)
	var nfe fleet.NotFoundError
	require.ErrorAs(t, err, &nfe)
}

// Helper function to get No Team webhook settings from the database.
func getNoTeamWebhookSettings(ctx context.Context, t *testing.T, ds *mysql.Datastore) fleet.FailingPoliciesWebhookSettings {
	cfg, err := ds.DefaultTeamConfig(ctx)
	require.NoError(t, err)
	require.NotNil(t, cfg)
	return cfg.WebhookSettings.FailingPoliciesWebhook
}

// noTeamWebhookPolicyIDs returns the No Team policies that have the webhook or ticket automation on.
func noTeamWebhookPolicyIDs(ctx context.Context, t *testing.T, ds *mysql.Datastore) []uint {
	policies, _, err := ds.ListTeamPolicies(ctx, 0, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	var ids []uint
	for _, p := range policies {
		if p.WebhooksAndTicketsEnabled {
			ids = append(ids, p.ID)
		}
	}
	return ids
}

// Helper function to verify No Team webhook settings match expected values
func verifyNoTeamWebhookSettings(ctx context.Context, t *testing.T, ds *mysql.Datastore, expected fleet.FailingPoliciesWebhookSettings) {
	actual := getNoTeamWebhookSettings(ctx, t, ds)

	require.Equal(t, expected.Enable, actual.Enable)
	if expected.Enable {
		require.Equal(t, expected.DestinationURL, actual.DestinationURL)
		require.Equal(t, expected.HostBatchSize, actual.HostBatchSize)
	}
}

func (s *enterpriseIntegrationGitopsTestSuite) TestNoTeamWebhookSettings() {
	t := s.T()
	ctx := t.Context()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	var webhookSettings fleet.FailingPoliciesWebhookSettings

	// Set the required environment variables
	t.Setenv("FLEET_URL", s.Server.URL)

	// Create a global config file
	const globalTemplate = `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
    - secret: global_secret
policies:
reports:
`

	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(globalTemplate)
	require.NoError(t, err)
	err = globalFile.Close()
	require.NoError(t, err)

	// Create an unassigned.yml file with webhook settings
	const noTeamTemplateWithWebhook = `
name: Unassigned
policies:
  - name: No Team Test Policy
    query: SELECT 1 FROM osquery_info WHERE version = '0.0.0';
    description: Test policy for no team
    resolution: This is a test
    webhooks_and_tickets_enabled: true
controls:
software:
settings:
  webhook_settings:
    failing_policies_webhook:
      enable_failing_policies_webhook: true
      destination_url: https://example.com/no-team-webhook
      host_batch_size: 50
`

	noTeamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = noTeamFile.WriteString(noTeamTemplateWithWebhook)
	require.NoError(t, err)
	err = noTeamFile.Close()
	require.NoError(t, err)
	noTeamFilePath := filepath.Join(filepath.Dir(noTeamFile.Name()), "unassigned.yml")
	err = os.Rename(noTeamFile.Name(), noTeamFilePath)
	require.NoError(t, err)

	// policy_ids was removed in Fleet 5.
	policyIDsFilePath := filepath.Join(t.TempDir(), "unassigned.yml")
	require.NoError(t, os.WriteFile(policyIDsFilePath, []byte(noTeamTemplateWithWebhook+"      policy_ids: [1]\n"), 0o644))
	fleetctltest.RunAppCheckErr(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", policyIDsFilePath},
		policyIDsFilePath+`: The "settings.webhook_settings.failing_policies_webhook.policy_ids" key is not available anymore. `+
			"What to use instead: https://fleetdm.com/learn-more-about/fleet-5-upgrade")

	// Test dry-run first
	output := fleetctltest.RunAppForTest(t,
		[]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath, "--dry-run"})
	s.assertDryRunOutput(t, output)

	// Check that webhook settings are mentioned in the output
	require.Contains(t, output, "would've applied webhook settings for unassigned hosts")

	// Apply the configuration (non-dry-run)
	output = fleetctltest.RunAppForTest(t,
		[]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath})
	s.assertRealRunOutput(t, output)

	// Verify the output mentions webhook settings were applied
	require.Contains(t, output, "applying webhook settings for unassigned hosts")
	require.Contains(t, output, "applied webhook settings for unassigned hosts")

	// Verify webhook settings were actually applied by checking the database, and that the policy's
	// webhooks_and_tickets_enabled turned its automation on.
	noTeamPolicies, _, err := s.DS.ListTeamPolicies(ctx, 0, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, noTeamPolicies, 1)
	verifyNoTeamWebhookSettings(ctx, t, s.DS, fleet.FailingPoliciesWebhookSettings{
		Enable:         true,
		DestinationURL: "https://example.com/no-team-webhook",
		HostBatchSize:  50,
	})
	require.Equal(t, []uint{noTeamPolicies[0].ID}, noTeamWebhookPolicyIDs(ctx, t, s.DS))

	// Test updating webhook settings
	const noTeamTemplateUpdatedWebhook = `
name: Unassigned
policies:
  - name: No Team Test Policy
    query: SELECT 1 FROM osquery_info WHERE version = '0.0.0';
    description: Test policy for no team
    resolution: This is a test
controls:
software:
settings:
  webhook_settings:
    failing_policies_webhook:
      enable_failing_policies_webhook: false
      destination_url: https://updated.example.com/webhook
      host_batch_size: 100
`

	noTeamFileUpdated, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = noTeamFileUpdated.WriteString(noTeamTemplateUpdatedWebhook)
	require.NoError(t, err)
	err = noTeamFileUpdated.Close()
	require.NoError(t, err)
	noTeamFilePathUpdated := filepath.Join(filepath.Dir(noTeamFileUpdated.Name()), "unassigned.yml")
	err = os.Rename(noTeamFileUpdated.Name(), noTeamFilePathUpdated)
	require.NoError(t, err)

	// Apply the updated configuration
	output = fleetctltest.RunAppForTest(t,
		[]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePathUpdated})

	// Verify the output still mentions webhook settings were applied
	require.Contains(t, output, "applying webhook settings for unassigned hosts")
	require.Contains(t, output, "applied webhook settings for unassigned hosts")

	// Verify webhook settings were updated
	verifyNoTeamWebhookSettings(ctx, t, s.DS, fleet.FailingPoliciesWebhookSettings{
		Enable:         false,
		DestinationURL: "https://updated.example.com/webhook",
		HostBatchSize:  100,
	})
	// The policy leaves webhooks_and_tickets_enabled out, so its automation is off.
	require.Empty(t, noTeamWebhookPolicyIDs(ctx, t, s.DS))

	// Test removing webhook settings entirely
	const noTeamTemplateNoWebhook = `
name: Unassigned
policies:
  - name: No Team Test Policy
    query: SELECT 1 FROM osquery_info WHERE version = '0.0.0';
    description: Test policy for no team
    resolution: This is a test
controls:
software:
`

	noTeamFileNoWebhook, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = noTeamFileNoWebhook.WriteString(noTeamTemplateNoWebhook)
	require.NoError(t, err)
	err = noTeamFileNoWebhook.Close()
	require.NoError(t, err)
	noTeamFilePathNoWebhook := filepath.Join(filepath.Dir(noTeamFileNoWebhook.Name()), "unassigned.yml")
	err = os.Rename(noTeamFileNoWebhook.Name(), noTeamFilePathNoWebhook)
	require.NoError(t, err)

	// Apply configuration without webhook settings
	output = fleetctltest.RunAppForTest(t,
		[]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePathNoWebhook})

	// Verify webhook settings are mentioned as being applied (they're applied as nil to clear)
	require.Contains(t, output, "applying webhook settings for unassigned hosts")
	require.Contains(t, output, "applied webhook settings for unassigned hosts")

	// Verify webhook settings were cleared
	verifyNoTeamWebhookSettings(ctx, t, s.DS, fleet.FailingPoliciesWebhookSettings{
		Enable: false,
	})

	// Test case: team_settings exists but webhook_settings is nil
	// First, set webhook settings again
	output = fleetctltest.RunAppForTest(t,
		[]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath})
	require.Contains(t, output, "applied webhook settings for unassigned hosts")

	// Verify webhook was set
	webhookSettings = getNoTeamWebhookSettings(ctx, t, s.DS)
	require.True(t, webhookSettings.Enable)

	// Now apply config with team_settings but no webhook_settings
	const noTeamTemplateTeamSettingsNoWebhook = `
name: Unassigned
policies:
  - name: No Team Test Policy
    query: SELECT 1 FROM osquery_info WHERE version = '0.0.0';
    description: Test policy for no team
    resolution: This is a test
controls:
software:
settings:
`
	noTeamFileTeamNoWebhook, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = noTeamFileTeamNoWebhook.WriteString(noTeamTemplateTeamSettingsNoWebhook)
	require.NoError(t, err)
	err = noTeamFileTeamNoWebhook.Close()
	require.NoError(t, err)
	noTeamFilePathTeamNoWebhook := filepath.Join(filepath.Dir(noTeamFileTeamNoWebhook.Name()), "unassigned.yml")
	err = os.Rename(noTeamFileTeamNoWebhook.Name(), noTeamFilePathTeamNoWebhook)
	require.NoError(t, err)

	// Apply configuration with team_settings but no webhook_settings
	output = fleetctltest.RunAppForTest(t,
		[]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePathTeamNoWebhook})

	// Verify webhook settings are cleared
	require.Contains(t, output, "applying webhook settings for unassigned hosts")
	require.Contains(t, output, "applied webhook settings for unassigned hosts")

	// Verify webhook settings are disabled
	verifyNoTeamWebhookSettings(ctx, t, s.DS, fleet.FailingPoliciesWebhookSettings{
		Enable: false,
	})

	// Test case: webhook_settings exists but failing_policies_webhook is nil
	// First, set webhook settings again
	output = fleetctltest.RunAppForTest(t,
		[]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath})
	require.Contains(t, output, "applied webhook settings for unassigned hosts")

	// Verify webhook was set
	webhookSettings = getNoTeamWebhookSettings(ctx, t, s.DS)
	require.True(t, webhookSettings.Enable)

	// Now apply config with webhook_settings but no failing_policies_webhook
	const noTeamTemplateWebhookNoFailing = `
name: Unassigned
policies:
  - name: No Team Test Policy
    query: SELECT 1 FROM osquery_info WHERE version = '0.0.0';
    description: Test policy for no team
    resolution: This is a test
controls:
software:
settings:
  webhook_settings:
`
	noTeamFileWebhookNoFailing, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = noTeamFileWebhookNoFailing.WriteString(noTeamTemplateWebhookNoFailing)
	require.NoError(t, err)
	err = noTeamFileWebhookNoFailing.Close()
	require.NoError(t, err)
	noTeamFilePathWebhookNoFailing := filepath.Join(filepath.Dir(noTeamFileWebhookNoFailing.Name()), "unassigned.yml")
	err = os.Rename(noTeamFileWebhookNoFailing.Name(), noTeamFilePathWebhookNoFailing)
	require.NoError(t, err)

	// Apply configuration with webhook_settings but no failing_policies_webhook
	output = fleetctltest.RunAppForTest(t,
		[]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePathWebhookNoFailing})

	// Verify webhook settings are cleared
	require.Contains(t, output, "applying webhook settings for unassigned hosts")
	require.Contains(t, output, "applied webhook settings for unassigned hosts")

	// Verify webhook settings are disabled
	verifyNoTeamWebhookSettings(ctx, t, s.DS, fleet.FailingPoliciesWebhookSettings{
		Enable: false,
	})
}

func (s *enterpriseIntegrationGitopsTestSuite) TestRemoveCustomSettingsFromDefaultYAML() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	// Set the required environment variables
	t.Setenv("FLEET_URL", s.Server.URL)

	// setup custom settings profile
	profileFile, err := os.CreateTemp(t.TempDir(), "*.mobileconfig")
	require.NoError(t, err)
	_, err = profileFile.WriteString(test.GenerateMDMAppleProfile("test", "test", uuid.NewString()))
	require.NoError(t, err)
	err = profileFile.Close()
	require.NoError(t, err)

	// global file setup with custom settings
	const (
		globalTemplateWithCustomSettings = `
agent_options:
controls:
  apple_settings:
    configuration_profiles:
      - path: %s
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`
	)

	globalFile, err := os.CreateTemp(filepath.Dir(profileFile.Name()), "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(fmt.Sprintf(globalTemplateWithCustomSettings, profileFile.Name()))
	require.NoError(t, err)
	err = globalFile.Close()
	require.NoError(t, err)

	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name()}))

	profiles, err := s.DS.ListMDMAppleConfigProfiles(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, 1, len(profiles))

	// global file setup without custom settings
	const (
		globalTemplateWithoutCustomSettings = `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`
	)

	globalFile, err = os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(globalTemplateWithoutCustomSettings)
	require.NoError(t, err)
	err = globalFile.Close()
	require.NoError(t, err)

	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name()}))

	// Check profile does not exist
	profiles, err = s.DS.ListMDMAppleConfigProfiles(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, 0, len(profiles))
}

func (s *enterpriseIntegrationGitopsTestSuite) TestMacOSSetup() {
	t := s.T()
	ctx := context.Background()

	originalAppConfig, err := s.DS.AppConfig(ctx)
	require.NoError(t, err)
	t.Cleanup(func() {
		err := s.DS.SaveAppConfig(ctx, originalAppConfig)
		require.NoError(t, err)
	})

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	bootstrapServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "testdata/signed.pkg")
	}))
	defer bootstrapServer.Close()

	// Omitting the key must clear it.
	const bootstrapSettingsSet = "macos_enable_bootstrap_package_during_manual_enrollment: true\n    macos_enable_bootstrap_package_during_migration: true"

	const (
		globalConfig = `
agent_options:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`

		globalConfigOnly = `
agent_options:
controls:
  setup_experience:
    macos_bootstrap_package: %s
    macos_manual_agent_install: %t
    %s
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`

		noTeamConfig = `name: Unassigned
controls:
  setup_experience:
    macos_bootstrap_package: %s
    macos_manual_agent_install: true
    macos_enable_bootstrap_package_during_manual_enrollment: true
    macos_enable_bootstrap_package_during_migration: true
policies:
software:
`

		teamConfig = `
controls:
  setup_experience:
    macos_bootstrap_package: %s
    macos_manual_agent_install: %t
    %s
software:
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
`
	)

	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(globalConfig)
	require.NoError(t, err)
	err = globalFile.Close()
	require.NoError(t, err)

	noTeamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = noTeamFile.WriteString(fmt.Sprintf(noTeamConfig, bootstrapServer.URL))
	require.NoError(t, err)
	err = noTeamFile.Close()
	require.NoError(t, err)
	noTeamFilePath := filepath.Join(filepath.Dir(noTeamFile.Name()), "unassigned.yml")
	err = os.Rename(noTeamFile.Name(), noTeamFilePath)
	require.NoError(t, err)

	teamName := uuid.NewString()
	teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = teamFile.WriteString(fmt.Sprintf(teamConfig, bootstrapServer.URL, true, bootstrapSettingsSet, teamName))
	require.NoError(t, err)
	err = teamFile.Close()
	require.NoError(t, err)
	teamFileClear, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = teamFileClear.WriteString(fmt.Sprintf(teamConfig, bootstrapServer.URL, false, "", teamName))
	require.NoError(t, err)
	err = teamFileClear.Close()
	require.NoError(t, err)

	globalFileOnlySet, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFileOnlySet.WriteString(fmt.Sprintf(globalConfigOnly, bootstrapServer.URL, true, bootstrapSettingsSet))
	require.NoError(t, err)
	err = globalFileOnlySet.Close()
	require.NoError(t, err)
	globalFileOnlyClear, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFileOnlyClear.WriteString(fmt.Sprintf(globalConfigOnly, bootstrapServer.URL, false, ""))
	require.NoError(t, err)
	err = globalFileOnlyClear.Close()
	require.NoError(t, err)

	// Set the required environment variables
	t.Setenv("FLEET_URL", s.Server.URL)

	// Apply configs
	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t,
		[]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath, "-f", teamFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t,
		[]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath, "-f", teamFile.Name()}))

	appConfig, err := s.DS.AppConfig(ctx)
	require.NoError(t, err)
	assert.True(t, appConfig.MDM.MacOSSetup.ManualAgentInstall.Value)
	assert.True(t, appConfig.MDM.MacOSSetup.MacOSEnableBootstrapPackageDuringManualEnrollment)
	assert.True(t, appConfig.MDM.MacOSSetup.MacOSEnableBootstrapPackageDuringMigration)

	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)
	assert.True(t, team.Config.MDM.MacOSSetup.ManualAgentInstall.Value)
	assert.True(t, team.Config.MDM.MacOSSetup.MacOSEnableBootstrapPackageDuringManualEnrollment)
	assert.True(t, team.Config.MDM.MacOSSetup.MacOSEnableBootstrapPackageDuringMigration)

	// Apply global configs without no-team
	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t,
		[]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFileOnlyClear.Name(), "-f", teamFileClear.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t,
		[]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFileOnlyClear.Name(), "-f", teamFileClear.Name()}))
	appConfig, err = s.DS.AppConfig(ctx)
	require.NoError(t, err)
	assert.False(t, appConfig.MDM.MacOSSetup.ManualAgentInstall.Value)
	assert.False(t, appConfig.MDM.MacOSSetup.MacOSEnableBootstrapPackageDuringManualEnrollment)
	assert.False(t, appConfig.MDM.MacOSSetup.MacOSEnableBootstrapPackageDuringMigration)
	team, err = s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)
	assert.False(t, team.Config.MDM.MacOSSetup.ManualAgentInstall.Value)
	assert.False(t, team.Config.MDM.MacOSSetup.MacOSEnableBootstrapPackageDuringManualEnrollment)
	assert.False(t, team.Config.MDM.MacOSSetup.MacOSEnableBootstrapPackageDuringMigration)

	// Apply global configs only
	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t,
		[]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFileOnlySet.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFileOnlySet.Name()}))
	appConfig, err = s.DS.AppConfig(ctx)
	require.NoError(t, err)
	assert.True(t, appConfig.MDM.MacOSSetup.ManualAgentInstall.Value)
	assert.True(t, appConfig.MDM.MacOSSetup.MacOSEnableBootstrapPackageDuringManualEnrollment)
	assert.True(t, appConfig.MDM.MacOSSetup.MacOSEnableBootstrapPackageDuringMigration)
}

func (s *enterpriseIntegrationGitopsTestSuite) TestFleetGitOpsDeletesNonManagedLabels() {
	t := s.T()
	ctx := context.Background()

	// Set the required environment variables
	t.Setenv("FLEET_SERVER_URL", s.Server.URL)
	t.Setenv("ORG_NAME", "Around the block")

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	var someUser fleet.User
	for _, u := range s.Users {
		someUser = u
		break
	}

	// 'nonManagedLabel' is associated with a software installer and is
	// not managed in the ops file so it should be deleted.
	nonManagedLabel, err := s.DS.NewLabel(ctx, &fleet.Label{
		Name:  t.Name(),
		Query: "bye bye label",
	})
	require.NoError(t, err)

	installer, err := fleet.NewTempFileReader(strings.NewReader("echo"), t.TempDir)
	require.NoError(t, err)

	_, _, err = s.DS.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript: "install zoo",
		InstallerFile: installer,
		StorageID:     uuid.NewString(),
		Filename:      "zoo.pkg",
		Title:         "zoo",
		Source:        "apps",
		Version:       "0.0.1",
		UserID:        someUser.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{
			LabelScope: fleet.LabelScopeIncludeAny,
			ByName: map[string]fleet.LabelIdent{nonManagedLabel.Name: {
				LabelID:   nonManagedLabel.ID,
				LabelName: nonManagedLabel.Name,
			}},
		},
	})
	require.NoError(t, err)

	opsFile := path.Join("..", "..", "fleetctl", "testdata", "gitops", "global_config_no_paths.yml")
	_ = fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", opsFile})

	// Check label was removed successfully
	result, err := s.DS.LabelIDsByName(ctx, []string{nonManagedLabel.Name}, fleet.TeamFilter{})
	require.NoError(t, err)
	require.Empty(t, result)
}

func (s *enterpriseIntegrationGitopsTestSuite) TestMacOSSetupScriptWithFleetSecret() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	const secretName = "MY_SECRET"
	const secretValue = "my-secret-value"

	// Set the required environment variables
	t.Setenv("FLEET_URL", s.Server.URL)
	t.Setenv("FLEET_SECRET_"+secretName, secretValue)

	// Create a script file that uses the fleet secret
	scriptFile, err := os.CreateTemp(t.TempDir(), "*.sh")
	require.NoError(t, err)
	_, err = scriptFile.WriteString(`echo "Using secret: $FLEET_SECRET_` + secretName)
	require.NoError(t, err)
	err = scriptFile.Close()
	require.NoError(t, err)

	// Create a no-team file with the script
	const noTeamTemplate = `name: Unassigned
policies:
controls:
  setup_experience:
    macos_script: %s
software:
`
	noTeamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = noTeamFile.WriteString(fmt.Sprintf(noTeamTemplate, scriptFile.Name()))
	require.NoError(t, err)
	err = noTeamFile.Close()
	require.NoError(t, err)
	noTeamFilePath := filepath.Join(filepath.Dir(noTeamFile.Name()), "unassigned.yml")
	err = os.Rename(noTeamFile.Name(), noTeamFilePath)
	require.NoError(t, err)

	// Create a global file
	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(`
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`)
	require.NoError(t, err)

	// Apply the configs
	s.assertDryRunOutputWithDeprecation(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath, "--dry-run"}), true)
	s.assertRealRunOutputWithDeprecation(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath}), true)

	// Verify the script was saved
	_, err = s.DS.GetSetupExperienceScript(ctx, nil)
	require.NoError(t, err)

	// Verify the secret was saved
	secretVariables, err := s.DS.GetSecretVariables(ctx, []string{secretName})
	require.NoError(t, err)
	require.Equal(t, secretVariables[0].Name, secretName)
	require.Equal(t, secretVariables[0].Value, secretValue)
}

// TestEnvSubstitutionInProfiles tests that only FLEET_SECRET_ prefixed env vars are saved as secrets
func (s *enterpriseIntegrationGitopsTestSuite) TestEnvSubstitutionInProfiles() {
	t := s.T()
	ctx := t.Context()
	tempDir := t.TempDir()

	// Create a test configuration profile with both valid and invalid secret references
	profileContent := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>PayloadContent</key>
    <array>
        <dict>
            <key>PayloadDisplayName</key>
            <string>Test Profile</string>
            <key>PayloadIdentifier</key>
            <string>com.fleet.test.env</string>
            <key>PayloadType</key>
            <string>Configuration</string>
            <key>PayloadUUID</key>
            <string>12345678-1234-1234-1234-123456789012</string>
            <key>PayloadVersion</key>
            <integer>1</integer>
            <key>TestSecretValue</key>
            <string>$FLEET_SECRET_TEST_SECRET</string>
            <key>TestInvalidSecret</key>
            <string>$FLEET_DUO_CERTIFICATE_SECRET</string>
            <key>TestPlainValue</key>
            <string>$HOME</string>
        </dict>
    </array>
    <key>PayloadDisplayName</key>
    <string>Test Profile</string>
    <key>PayloadIdentifier</key>
    <string>com.fleet.test.env</string>
    <key>PayloadType</key>
    <string>Configuration</string>
    <key>PayloadUUID</key>
    <string>12345678-1234-1234-1234-123456789012</string>
    <key>PayloadVersion</key>
    <integer>1</integer>
</dict>
</plist>`

	// Write the profile to a file
	profilePath := filepath.Join(tempDir, "test-profile.mobileconfig")
	err := os.WriteFile(profilePath, []byte(profileContent), 0o644) //nolint:gosec // test code
	require.NoError(t, err)

	// Create a GitOps config file that references the profile
	// Note: Environment variables in the YAML config itself get expanded,
	// but not in the referenced profile files
	gitopsConfig := fmt.Sprintf(`
org_settings:
  server_settings:
    server_url: %s
  secrets:
    - secret: test_secret
agent_options:
  config:
    decorators:
      load:
        - SELECT uuid AS host_uuid FROM system_info;
controls:
  apple_settings:
    configuration_profiles:
      - path: %s
reports: []
policies: []
`, s.Server.URL, profilePath)

	configPath := filepath.Join(tempDir, "gitops.yml")
	err = os.WriteFile(configPath, []byte(gitopsConfig), 0o644) //nolint:gosec // test code
	require.NoError(t, err)

	// Create a GitOps user
	gitOpsUser := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, gitOpsUser)

	// Set the environment variable for the valid secret
	t.Setenv("FLEET_SECRET_TEST_SECRET", "super_secret_value_123")
	t.Setenv("FLEET_DUO_CERTIFICATE_SECRET", "should_not_be_saved")
	t.Setenv("HOME", "also_not_saved")

	// Run GitOps dry-run - should fail without the required secret
	// First, unset the environment variable to trigger the error
	_ = os.Unsetenv("FLEET_SECRET_TEST_SECRET")
	_, err = fleetctltest.RunAppNoChecks([]string{"gitops", "--config", fleetctlConfig.Name(), "-f", configPath, "--dry-run"})
	require.ErrorContains(t, err, "FLEET_SECRET_TEST_SECRET")

	// Set the env var again and run for real
	t.Setenv("FLEET_SECRET_TEST_SECRET", "super_secret_value_123")
	_ = fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", configPath})

	// Verify that the secret was saved to the server
	secrets, err := s.DS.GetSecretVariables(ctx, []string{"TEST_SECRET"})
	require.NoError(t, err)
	require.Len(t, secrets, 1)
	assert.Equal(t, "TEST_SECRET", secrets[0].Name)
	assert.Equal(t, "super_secret_value_123", secrets[0].Value)

	// Verify that non-FLEET_SECRET_ variables were NOT saved
	notSaved, err := s.DS.GetSecretVariables(ctx, []string{"DUO_CERTIFICATE_SECRET", "HOME"})
	require.NoError(t, err)
	assert.Empty(t, notSaved, "Non-FLEET_SECRET_ variables should not be saved")

	// Verify that the profile content has the expected substitutions:
	// - $FLEET_SECRET_* variables should remain as-is (substituted at delivery time)
	// - Other env vars should be expanded during GitOps
	profiles, err := s.DS.ListMDMAppleConfigProfiles(ctx, nil)
	require.NoError(t, err)

	foundProfile := false
	for _, profile := range profiles {
		t.Logf("Found profile: %s", profile.Name)
		if strings.Contains(profile.Name, "test-profile") || strings.Contains(profile.Identifier, "com.fleet.test.env") {
			foundProfile = true
			// $FLEET_SECRET_* variables should NOT be expanded (they're expanded at delivery time)
			assert.Contains(t, string(profile.Mobileconfig), "$FLEET_SECRET_TEST_SECRET")
			// Non-FLEET_SECRET_/FLEET_VAR_ variables SHOULD be expanded during GitOps
			assert.Contains(t, string(profile.Mobileconfig), "should_not_be_saved") // Value of $FLEET_DUO_CERTIFICATE_SECRET
			assert.Contains(t, string(profile.Mobileconfig), "also_not_saved")      // Value of $HOME
			// The original variable names should NOT be present
			assert.NotContains(t, string(profile.Mobileconfig), "$FLEET_DUO_CERTIFICATE_SECRET")
			assert.NotContains(t, string(profile.Mobileconfig), "$HOME")
			break
		}
	}
	assert.True(t, foundProfile, "Profile should be uploaded to the server")
}

// TestFleetSecretInDataTag tests that FLEET_SECRET_ variables in <data> tags of Apple profiles
// are handled properly.
func (s *enterpriseIntegrationGitopsTestSuite) TestFleetSecretInDataTag() {
	t := s.T()
	tempDir := t.TempDir()
	ctx := context.Background()

	// Sample certificate in base64 format (this is a dummy test certificate)
	testCertBase64 := `MIIDaTCCAlGgAwIBAgIUNQLezMUpmZK18DcLKt/XTRcLlK8wDQYJKoZIhvcNAQELBQAwRDEfMB0GA1UEAwwWRHVtbXkgVGVzdCBDZXJ0aWZpY2F0ZTEUMBIGA1UECgwLRXhhbXBsZSBPcmcxCzAJBgNVBAYTAlVTMB4XDTI1MDgxOTE3NDMwN1oXDTI2MDgxOTE3NDMwN1owRDEfMB0GA1UEAwwWRHVtbXkgVGVzdCBDZXJ0aWZpY2F0ZTEUMBIGA1UECgwLRXhhbXBsZSBPcmcxCzAJBgNVBAYTAlVTMIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEA07Np/w5WpFVLlMKX3dZSxwo+c2uwP2glTN0HA5c/6UOQRR9c91yoGGJsD4pfqhtIMSTFw7po3n/PjhGDe/WH+utK+ZIcD0nGD6SvmOggyoohHs81eIOjJAEJjxzhk7eLTVpUI2EnPe/24ei/dgkK59As9qQyH/y+CoR8JIYbNCJH5YLC2Pa44V84QWa2I5DHKUKrUXo9WsrRp1N1JjyaG/6hxLBJZ69e0QTrxxScboreRqVUR6oIEJRTchB+rDG5dxXzCQE6/F8N3qR76t23wd3CLmrcXoEc1P2P331Qzi0KXNXjdJFf0plmfRkT/IWgfM81Vfon1QwENwRSBNmPfQIDAQABo1MwUTAdBgNVHQ4EFgQU9q7SDfQRbJ31snRt2sZzx5sdEpYwHwYDVR0jBBgwFoAU9q7SDfQRbJ31snRt2sZzx5sdEpYwDwYDVR0TAQH/BAUwAwEB/zANBgkqhkiG9w0BAQsFAAOCAQEAYwH42JP45SnZejSF74OcYt8fp08jCWHOiFC3QEo3cROXVn6AWjEbzuQpOxRWF9EizNA83c4E6I+kQVztiuv9bUKGuLFeYb9lUZe8HOvH+j22MtGvZrDPygsJc8TavdkxAsu6OiNQZrYiCFzixkKS9b5p/1B93GBh62OFnV1nUBS8PzAZhOAyJ8UcEhr+GNzZG99/wOkcB0uwxmIb8x8sB3KnQ0qef/qnmgeWxlJlDc/SZ2/4PgtaluZ+noDfNPzaQn4eJNnBz0OTqZ9yuKALeE1WHk8U13zSdc1GNVLhXOrEHegPK5bBmA/lpIQ6HrkwUX7MJ3vK0AD3LjaTzXltDQ==`

	// Create a test team first
	team, err := s.DS.NewTeam(ctx, &fleet.Team{
		Name: "Test Team for Secret in Data Tag",
	})
	require.NoError(t, err)

	// Create a profile with $FLEET_SECRET_DUO_CERTIFICATE in a <data> tag
	// This mimics the real-world scenario where the certificate should be base64 encoded
	profileContent := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
    <dict>
        <key>PayloadContent</key>
        <array>
            <dict>
                <key>PayloadType</key>
                <string>com.apple.security.root</string>
                <key>PayloadVersion</key>
                <integer>1</integer>
                <key>PayloadIdentifier</key>
                <string>com.example.test.cert</string>
                <key>PayloadUUID</key>
                <string>11111111-2222-3333-4444-555555555555</string>
                <key>PayloadDisplayName</key>
                <string>Test Root Certificate</string>
                <key>PayloadContent</key>
                <data>$FLEET_SECRET_DUO_CERTIFICATE</data>
            </dict>
        </array>
        <key>PayloadType</key>
        <string>Configuration</string>
        <key>PayloadVersion</key>
        <integer>1</integer>
        <key>PayloadIdentifier</key>
        <string>com.example.test.profile</string>
        <key>PayloadUUID</key>
        <string>aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee</string>
        <key>PayloadDisplayName</key>
        <string>Test MDM Profile with Base64</string>
    </dict>
</plist>`

	// Write the profile to a file
	profilePath := filepath.Join(tempDir, "rootcert-secret.mobileconfig")
	err = os.WriteFile(profilePath, []byte(profileContent), 0o644) //nolint:gosec
	require.NoError(t, err)

	// Create a team GitOps config file that references the profile
	teamConfig := fmt.Sprintf(`
name: %s
settings:
  secrets:
    - secret: test_secret
agent_options:
  config:
    decorators:
      load:
        - SELECT uuid AS host_uuid FROM system_info;
controls:
  apple_settings:
    configuration_profiles:
      - path: %s
reports:
policies:
software:
`, team.Name, profilePath)

	configPath := filepath.Join(tempDir, "team-gitops.yml")
	err = os.WriteFile(configPath, []byte(teamConfig), 0o644) //nolint:gosec
	require.NoError(t, err)

	// Create a GitOps user
	gitOpsUser := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, gitOpsUser)

	// Set the environment variable with the base64-encoded certificate
	t.Setenv("FLEET_SECRET_DUO_CERTIFICATE", testCertBase64)

	// The fix expands FLEET_SECRET_ variables for validation only, allowing the profile to be parsed
	_, err = fleetctltest.RunAppNoChecks([]string{"gitops", "--config", fleetctlConfig.Name(), "-f", configPath, "--dry-run"})
	require.NoError(t, err, "GitOps dry-run should succeed with the fix")

	// Also test without dry-run to confirm it works
	_, err = fleetctltest.RunAppNoChecks([]string{"gitops", "--config", fleetctlConfig.Name(), "-f", configPath})
	require.NoError(t, err, "GitOps should succeed with the fix")

	// Verify that the profile stored on the server still has the unexpanded variable
	profiles, err := s.DS.ListMDMAppleConfigProfiles(ctx, &team.ID)
	require.NoError(t, err)
	require.Len(t, profiles, 1)
	// The stored profile should still contain the unexpanded variable, not the actual secret
	require.Contains(t, string(profiles[0].Mobileconfig), "$FLEET_SECRET_DUO_CERTIFICATE",
		"Profile should still contain unexpanded FLEET_SECRET variable")
}

func (s *enterpriseIntegrationGitopsTestSuite) TestAddManualLabels() {
	t := s.T()
	ctx := context.Background()

	user := fleet.User{
		Name:       "Admin User",
		Email:      uuid.NewString() + "@example.com",
		GlobalRole: ptr.String(fleet.RoleAdmin),
	}
	require.NoError(t, user.SetPassword(test.GoodPassword, 10, 10))
	_, err := s.DS.NewUser(context.Background(), &user)
	require.NoError(t, err)

	fleetctlConfig := s.createFleetctlConfig(t, user)

	// Add some hosts
	host1, err := s.DS.NewHost(context.Background(), &fleet.Host{
		UUID:           "uuid-1",
		Hostname:       "host1",
		Platform:       "linux",
		HardwareSerial: "serial1",
	})
	require.NoError(t, err)
	host2, err := s.DS.NewHost(context.Background(), &fleet.Host{
		UUID:           "uuid-2",
		Hostname:       "host2",
		Platform:       "linux",
		HardwareSerial: "serial2",
	})
	require.NoError(t, err)
	host3, err := s.DS.NewHost(context.Background(), &fleet.Host{
		UUID:           "uuid-3",
		Hostname:       "host3",
		Platform:       "linux",
		HardwareSerial: "serial3",
	})
	require.NoError(t, err)
	host4, err := s.DS.NewHost(context.Background(), &fleet.Host{
		UUID:           "uuid-4",
		Hostname:       "host4",
		Platform:       "linux",
		HardwareSerial: "serial4",
	})
	require.NoError(t, err)
	// Add a host whose UUID starts with the ID of host4 (probably ID 4,
	// but get it from the record just in case.)
	// host4 should _not_ be added to the label (see issue #34236), and listing its hostname doesn't add it either.
	host5, err := s.DS.NewHost(context.Background(), &fleet.Host{
		UUID:           fmt.Sprintf("%duuid-5", host4.ID),
		Hostname:       "dummy",
		Platform:       "linux",
		HardwareSerial: "dummy",
	})
	require.NoError(t, err)

	// Create a global file
	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(fmt.Sprintf(`
agent_options:
controls:
org_settings:
  secrets:
  - secret: test_secret
policies:
reports:
labels:
  - name: my-label
    label_membership_type: manual
    hosts:
    - %s
    - %s
    - %d
    - %s
    - %s
    - dummy
`, host1.UUID, host2.HardwareSerial, host3.ID, host5.UUID, host4.Hostname))
	require.NoError(t, err)

	// Apply the configs
	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name()}))

	// Verify the label was created and has the correct hosts
	labels, err := s.DS.LabelsByName(ctx, []string{"my-label"}, fleet.TeamFilter{})
	require.NoError(t, err)
	require.Len(t, labels, 1)
	label := labels["my-label"]
	// Get the hosts for the label
	labelHosts, err := s.DS.ListHostsInLabel(ctx, fleet.TeamFilter{User: &user}, label.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, labelHosts, 4)
	// Get the IDs of the hosts
	var labelHostIDs []uint
	for _, h := range labelHosts {
		labelHostIDs = append(labelHostIDs, h.ID)
	}
	// Verify the correct hosts were added to the label
	require.ElementsMatch(t, labelHostIDs, []uint{host1.ID, host2.ID, host3.ID, host5.ID})
}

func (s *enterpriseIntegrationGitopsTestSuite) TestManualLabelOmitHostsPreservesMembership() {
	t := s.T()
	ctx := context.Background()

	user := fleet.User{
		Name:       "Admin User",
		Email:      uuid.NewString() + "@example.com",
		GlobalRole: ptr.String(fleet.RoleAdmin),
	}
	require.NoError(t, user.SetPassword(test.GoodPassword, 10, 10))
	_, err := s.DS.NewUser(context.Background(), &user)
	require.NoError(t, err)

	fleetctlConfig := s.createFleetctlConfig(t, user)

	host1, err := s.DS.NewHost(ctx, &fleet.Host{
		UUID:           "omit-hosts-uuid-1",
		Hostname:       "omit-hosts-host1",
		Platform:       "linux",
		HardwareSerial: "omit-hosts-serial1",
	})
	require.NoError(t, err)
	host2, err := s.DS.NewHost(ctx, &fleet.Host{
		UUID:           "omit-hosts-uuid-2",
		Hostname:       "omit-hosts-host2",
		Platform:       "linux",
		HardwareSerial: "omit-hosts-serial2",
	})
	require.NoError(t, err)

	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)

	// Step 1: Apply a manual label with hosts.
	_, err = globalFile.WriteString(fmt.Sprintf(`
agent_options:
controls:
org_settings:
  secrets:
  - secret: test_secret
policies:
reports:
labels:
  - name: preserve-membership-label
    description: A manual label
    label_membership_type: manual
    hosts:
    - %s
    - %s
`, host1.HardwareSerial, host2.HardwareSerial))
	require.NoError(t, err)

	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name()}))

	labels, err := s.DS.LabelsByName(ctx, []string{"preserve-membership-label"}, fleet.TeamFilter{})
	require.NoError(t, err)
	label := labels["preserve-membership-label"]
	require.NotNil(t, label)
	labelHosts, err := s.DS.ListHostsInLabel(ctx, fleet.TeamFilter{User: &user}, label.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, labelHosts, 2)

	// Step 2: Re-apply the same label without the hosts key.
	require.NoError(t, os.WriteFile(globalFile.Name(), []byte(`
agent_options:
controls:
org_settings:
  secrets:
  - secret: test_secret
policies:
reports:
labels:
  - name: preserve-membership-label
    description: A manual label
    label_membership_type: manual
`), 0o644))

	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name()}))

	// Verify the hosts are still attached.
	labelHosts, err = s.DS.ListHostsInLabel(ctx, fleet.TeamFilter{User: &user}, label.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, labelHosts, 2, "omitting hosts key should preserve existing membership")
	var hostIDs []uint
	for _, h := range labelHosts {
		hostIDs = append(hostIDs, h.ID)
	}
	require.ElementsMatch(t, hostIDs, []uint{host1.ID, host2.ID})

	// Step 3: Re-apply with empty hosts to clear membership.
	require.NoError(t, os.WriteFile(globalFile.Name(), []byte(`
agent_options:
controls:
org_settings:
  secrets:
  - secret: test_secret
policies:
reports:
labels:
  - name: preserve-membership-label
    description: A manual label
    label_membership_type: manual
    hosts: []
`), 0o644))

	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name()}))

	// Verify hosts were cleared.
	labelHosts, err = s.DS.ListHostsInLabel(ctx, fleet.TeamFilter{User: &user}, label.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, labelHosts, 0, "empty hosts list should clear membership")
}

func (s *enterpriseIntegrationGitopsTestSuite) TestIPASoftwareInstallers() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)
	lbl, err := s.DS.NewLabel(ctx, &fleet.Label{Name: "Label1", Query: "SELECT 1"})
	require.NoError(t, err)
	require.NotZero(t, lbl.ID)

	const (
		globalTemplate = `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
labels:
  - name: Label1
    label_membership_type: dynamic
    query: SELECT 1
`

		noTeamTemplate = `name: Unassigned
controls:
policies:
software:
  packages:
%s
`
		teamTemplate = `
controls:
software:
  packages:
%s
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
`
	)

	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(globalTemplate)
	require.NoError(t, err)
	err = globalFile.Close()
	require.NoError(t, err)

	// create an .ipa software for the no-team config
	noTeamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = noTeamFile.WriteString(fmt.Sprintf(noTeamTemplate, `
      - url: ${SOFTWARE_INSTALLER_URL}/ipa_test.ipa
        self_service: true
`))
	require.NoError(t, err)
	err = noTeamFile.Close()
	require.NoError(t, err)
	noTeamFilePath := filepath.Join(filepath.Dir(noTeamFile.Name()), "unassigned.yml")
	err = os.Rename(noTeamFile.Name(), noTeamFilePath)
	require.NoError(t, err)

	// Set the required environment variables
	t.Setenv("FLEET_URL", s.Server.URL)
	testing_utils.StartSoftwareInstallerServer(t)

	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath, "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath}))

	// the ipa installer was created for no team
	titles, _, _, err := s.DS.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{AvailableForInstall: true, TeamID: ptr.Uint(0)},
		fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)

	require.Len(t, titles, 2)
	var sources, platforms []string
	for _, title := range titles {
		require.Equal(t, "ipa_test", title.Name)
		require.NotNil(t, title.BundleIdentifier)
		require.Equal(t, "com.ipa-test.ipa-test", *title.BundleIdentifier)
		sources = append(sources, title.Source)

		require.NotNil(t, title.SoftwarePackage)
		platforms = append(platforms, title.SoftwarePackage.Platform)
		require.Equal(t, "ipa_test.ipa", title.SoftwarePackage.Name)

		meta, err := s.DS.GetInHouseAppMetadataByTeamAndTitleID(ctx, nil, title.ID)
		require.NoError(t, err)
		require.True(t, meta.SelfService)
		require.Empty(t, meta.LabelsExcludeAny)
		require.Empty(t, meta.LabelsIncludeAny)
		require.Empty(t, meta.LabelsIncludeAll)
	}
	require.ElementsMatch(t, []string{"ios_apps", "ipados_apps"}, sources)
	require.ElementsMatch(t, []string{"ios", "ipados"}, platforms)

	// create a dummy install script, should be ignored for ipa apps
	scriptFile, err := os.CreateTemp(t.TempDir(), "*.sh")
	require.NoError(t, err)
	_, err = scriptFile.WriteString(`echo "dummy install script"`)
	require.NoError(t, err)
	err = scriptFile.Close()
	require.NoError(t, err)

	// create an .ipa software for the team config
	teamName := uuid.NewString()
	teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = teamFile.WriteString(fmt.Sprintf(teamTemplate, `
      - url: ${SOFTWARE_INSTALLER_URL}/ipa_test.ipa
        self_service: false
        install_script:
          path: `+scriptFile.Name()+`
        labels_include_any:
          - Label1
`, teamName))
	require.NoError(t, err)
	err = teamFile.Close()
	require.NoError(t, err)

	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFile.Name()}))

	// get the team ID
	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)

	// the ipa installer was created for the team
	titles, _, _, err = s.DS.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{AvailableForInstall: true, TeamID: &team.ID},
		fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)

	require.Len(t, titles, 2)
	sources, platforms = []string{}, []string{}
	for _, title := range titles {
		require.Equal(t, "ipa_test", title.Name)
		require.NotNil(t, title.BundleIdentifier)
		require.Equal(t, "com.ipa-test.ipa-test", *title.BundleIdentifier)
		sources = append(sources, title.Source)

		require.NotNil(t, title.SoftwarePackage)
		platforms = append(platforms, title.SoftwarePackage.Platform)
		require.Equal(t, "ipa_test.ipa", title.SoftwarePackage.Name)

		meta, err := s.DS.GetInHouseAppMetadataByTeamAndTitleID(ctx, &team.ID, title.ID)
		require.NoError(t, err)
		require.False(t, meta.SelfService)
		require.Empty(t, meta.LabelsExcludeAny)
		require.Empty(t, meta.LabelsIncludeAll)
		require.Len(t, meta.LabelsIncludeAny, 1)
		require.Equal(t, lbl.ID, meta.LabelsIncludeAny[0].LabelID)
		require.Empty(t, meta.InstallScript) // install script should be ignored for ipa apps
	}
	require.ElementsMatch(t, []string{"ios_apps", "ipados_apps"}, sources)
	require.ElementsMatch(t, []string{"ios", "ipados"}, platforms)

	// update the team config to clear the label condition
	err = os.WriteFile(teamFile.Name(), []byte(fmt.Sprintf(teamTemplate, `
      - url: ${SOFTWARE_INSTALLER_URL}/ipa_test.ipa
        labels_include_any:
`, teamName)), 0o644)
	require.NoError(t, err)

	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFile.Name()}))

	// the ipa installer was created for the team
	titles, _, _, err = s.DS.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{AvailableForInstall: true, TeamID: &team.ID},
		fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)

	require.Len(t, titles, 2)
	sources, platforms = []string{}, []string{}
	for _, title := range titles {
		require.Equal(t, "ipa_test", title.Name)
		require.NotNil(t, title.BundleIdentifier)
		require.Equal(t, "com.ipa-test.ipa-test", *title.BundleIdentifier)
		sources = append(sources, title.Source)

		require.NotNil(t, title.SoftwarePackage)
		platforms = append(platforms, title.SoftwarePackage.Platform)
		require.Equal(t, "ipa_test.ipa", title.SoftwarePackage.Name)

		meta, err := s.DS.GetInHouseAppMetadataByTeamAndTitleID(ctx, &team.ID, title.ID)
		require.NoError(t, err)
		require.False(t, meta.SelfService)
		require.Empty(t, meta.LabelsExcludeAny)
		require.Empty(t, meta.LabelsIncludeAny)
		require.Empty(t, meta.LabelsIncludeAll)
	}
	require.ElementsMatch(t, []string{"ios_apps", "ipados_apps"}, sources)
	require.ElementsMatch(t, []string{"ios", "ipados"}, platforms)

	// update the team config to clear all installers
	err = os.WriteFile(teamFile.Name(), []byte(fmt.Sprintf(teamTemplate, "", teamName)), 0o644)
	require.NoError(t, err)

	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFile.Name()}))

	titles, _, _, err = s.DS.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{AvailableForInstall: true, TeamID: &team.ID},
		fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)
	require.Len(t, titles, 0)
}

// TestGitOpsSoftwareDisplayName tests that display names for software packages and VPP apps
// are properly applied via GitOps.
func (s *enterpriseIntegrationGitopsTestSuite) TestGitOpsSoftwareDisplayName() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	const (
		globalTemplate = `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`

		noTeamTemplate = `name: Unassigned
controls:
policies:
software:
  packages:
    - url: ${SOFTWARE_INSTALLER_URL}/ruby.deb
      display_name: Custom Ruby Name
`

		teamTemplate = `
controls:
software:
  packages:
    - url: ${SOFTWARE_INSTALLER_URL}/ruby.deb
      display_name: Team Custom Ruby
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
`
	)

	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(globalTemplate)
	require.NoError(t, err)
	err = globalFile.Close()
	require.NoError(t, err)

	noTeamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = noTeamFile.WriteString(noTeamTemplate)
	require.NoError(t, err)
	err = noTeamFile.Close()
	require.NoError(t, err)
	noTeamFilePath := filepath.Join(filepath.Dir(noTeamFile.Name()), "unassigned.yml")
	err = os.Rename(noTeamFile.Name(), noTeamFilePath)
	require.NoError(t, err)

	teamName := uuid.NewString()
	teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = teamFile.WriteString(fmt.Sprintf(teamTemplate, teamName))
	require.NoError(t, err)
	err = teamFile.Close()
	require.NoError(t, err)

	// Set the required environment variables
	t.Setenv("FLEET_URL", s.Server.URL)
	testing_utils.StartSoftwareInstallerServer(t)

	// Apply configs
	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath, "-f", teamFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath, "-f", teamFile.Name()}))

	// get the team ID
	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)

	// Verify display name for no team
	noTeamTitles, _, _, err := s.DS.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{AvailableForInstall: true, TeamID: ptr.Uint(0)},
		fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)
	require.Len(t, noTeamTitles, 1)
	require.NotNil(t, noTeamTitles[0].SoftwarePackage)
	noTeamTitleID := noTeamTitles[0].ID

	// Verify the display name is stored in the database for no team
	var noTeamDisplayName string
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &noTeamDisplayName,
			"SELECT display_name FROM software_title_display_names WHERE team_id = ? AND software_title_id = ?",
			0, noTeamTitleID)
	})
	require.Equal(t, "Custom Ruby Name", noTeamDisplayName)

	// Verify display name for team
	teamTitles, _, _, err := s.DS.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{TeamID: &team.ID}, fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)
	require.Len(t, teamTitles, 1)
	require.NotNil(t, teamTitles[0].SoftwarePackage)
	teamTitleID := teamTitles[0].ID

	// Verify the display name is stored in the database for team
	var teamDisplayName string
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &teamDisplayName,
			"SELECT display_name FROM software_title_display_names WHERE team_id = ? AND software_title_id = ?",
			team.ID, teamTitleID)
	})
	require.Equal(t, "Team Custom Ruby", teamDisplayName)
}

// TestGitOpsSoftwareIcons tests that custom icons for software packages
// and fleet maintained apps are properly applied via GitOps.
func (s *enterpriseIntegrationGitopsTestSuite) TestGitOpsSoftwareIcons() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	const (
		globalTemplate = `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`

		noTeamTemplate = `name: Unassigned
controls:
policies:
software:
  packages:
    - url: ${SOFTWARE_INSTALLER_URL}/ruby.deb
      icon:
        path: %s/testdata/gitops/lib/icon.png
  fleet_maintained_apps:
    - slug: foo/darwin
      icon:
        path: %s/testdata/gitops/lib/icon.png
`

		teamTemplate = `
controls:
software:
  packages:
    - url: ${SOFTWARE_INSTALLER_URL}/ruby.deb
      icon:
        path: %s/testdata/gitops/lib/icon.png
  fleet_maintained_apps:
    - slug: foo/darwin
      icon:
        path: %s/testdata/gitops/lib/icon.png
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
`
	)

	// Get the absolute path to the directory of this test file
	_, currentFile, _, ok := runtime.Caller(0)
	require.True(t, ok, "failed to get runtime caller info")
	dirPath := filepath.Dir(currentFile)
	dirPath = filepath.Join(dirPath, "../../fleetctl")
	dirPath, err := filepath.Abs(filepath.Clean(dirPath))
	require.NoError(t, err)
	dirPath = copyGitOpsLib(t, dirPath)

	globalFile, err := os.CreateTemp(dirPath, "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(globalTemplate)
	require.NoError(t, err)
	err = globalFile.Close()
	require.NoError(t, err)

	noTeamFile, err := os.CreateTemp(dirPath, "*.yml")
	require.NoError(t, err)
	_, err = fmt.Fprintf(noTeamFile, noTeamTemplate, dirPath, dirPath)
	require.NoError(t, err)
	err = noTeamFile.Close()
	require.NoError(t, err)
	noTeamFilePath := filepath.Join(filepath.Dir(noTeamFile.Name()), "unassigned.yml")
	err = os.Rename(noTeamFile.Name(), noTeamFilePath)
	require.NoError(t, err)

	teamName := uuid.NewString()
	teamFile, err := os.CreateTemp(dirPath, "*.yml")
	require.NoError(t, err)
	_, err = fmt.Fprintf(teamFile, teamTemplate, dirPath, dirPath, teamName)
	require.NoError(t, err)
	err = teamFile.Close()
	require.NoError(t, err)

	// Set the required environment variables
	t.Setenv("FLEET_URL", s.Server.URL)
	testing_utils.StartSoftwareInstallerServer(t)

	// Mock server to serve fleet maintained app installer
	installerBytes := []byte("foo")
	installerServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(installerBytes)
	}))
	defer installerServer.Close()

	// Mock server to serve fleet maintained app manifest
	manifestServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var versions []*ma.FMAManifestApp
		versions = append(versions, &ma.FMAManifestApp{
			Version: "6.0",
			Queries: ma.FMAQueries{
				Exists: "SELECT 1 FROM osquery_info;",
			},
			InstallerURL:       installerServer.URL + "/foo.pkg",
			InstallScriptRef:   "foobaz",
			UninstallScriptRef: "foobaz",
			SHA256:             "no_check", // See ma.noCheckHash
		})

		manifest := ma.FMAManifestFile{
			Versions: versions,
			Refs: map[string]string{
				"foobaz": "Hello World!",
			},
		}

		err := json.NewEncoder(w).Encode(manifest)
		require.NoError(t, err)
	}))

	t.Cleanup(manifestServer.Close)
	dev_mode.SetOverride("FLEET_DEV_MAINTAINED_APPS_BASE_URL", manifestServer.URL, t)

	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO fleet_maintained_apps (name, slug, platform, unique_identifier)
			VALUES ('foo', 'foo/darwin', 'darwin', 'com.example.foo')`)
		return err
	})

	// Apply configs
	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath, "-f", teamFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", noTeamFilePath, "-f", teamFile.Name()}))

	// Get the team ID
	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)

	// Verify titles were added for no team
	noTeamTitles, _, _, err := s.DS.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{AvailableForInstall: true, TeamID: ptr.Uint(0)},
		fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)
	require.Len(t, noTeamTitles, 2)
	require.NotNil(t, noTeamTitles[0].SoftwarePackage)
	require.NotNil(t, noTeamTitles[1].SoftwarePackage)
	noTeamTitleIDs := []uint{noTeamTitles[0].ID, noTeamTitles[1].ID}

	// Verify the custom icon is stored in the database for no team
	var noTeamIconFilenames []string
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		stmt, args, err := sqlx.In("SELECT filename FROM software_title_icons WHERE team_id = ? AND software_title_id IN (?)", 0, noTeamTitleIDs)
		if err != nil {
			return err
		}
		return sqlx.SelectContext(ctx, q, &noTeamIconFilenames, stmt, args...)
	})
	require.Len(t, noTeamIconFilenames, 2)
	require.Equal(t, "icon.png", noTeamIconFilenames[0])
	require.Equal(t, "icon.png", noTeamIconFilenames[1])

	// Verify titles were added for team
	teamTitles, _, _, err := s.DS.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{TeamID: &team.ID}, fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)
	require.Len(t, teamTitles, 2)
	require.NotNil(t, teamTitles[0].SoftwarePackage)
	require.NotNil(t, teamTitles[1].SoftwarePackage)
	teamTitleIDs := []uint{teamTitles[0].ID, teamTitles[1].ID}

	// Verify the custom icon is stored in the database for team
	var teamIconFilenames []string
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		stmt, args, err := sqlx.In("SELECT filename FROM software_title_icons WHERE team_id = ? AND software_title_id IN (?)", team.ID, teamTitleIDs)
		if err != nil {
			return err
		}
		return sqlx.SelectContext(ctx, q, &teamIconFilenames, stmt, args...)
	})
	require.Len(t, teamIconFilenames, 2)
	require.Equal(t, "icon.png", teamIconFilenames[0])
	require.Equal(t, "icon.png", teamIconFilenames[1])
}

// TestGitOpsIconRecoversAfterClearingStaleHash documents the recovery path
// when an icon row's storage_id refers to bytes that are no longer in the
// store. The planner short-circuits any subsequent gitops run because the
// row's hash still matches the local YAML; clearing the row's storage_id
// forces the next run to re-upload.
func (s *enterpriseIntegrationGitopsTestSuite) TestGitOpsIconRecoversAfterClearingStaleHash() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	const (
		globalTemplate = `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`

		teamTemplate = `
controls:
software:
  packages:
    - url: ${SOFTWARE_INSTALLER_URL}/ruby.deb
      icon:
        path: %s/testdata/gitops/lib/icon.png
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
`
	)

	// Resolve the absolute path to the testdata icon used by the YAML.
	_, currentFile, _, ok := runtime.Caller(0)
	require.True(t, ok, "failed to get runtime caller info")
	dirPath := filepath.Dir(currentFile)
	dirPath = filepath.Join(dirPath, "../../fleetctl")
	dirPath, err := filepath.Abs(filepath.Clean(dirPath))
	require.NoError(t, err)
	dirPath = copyGitOpsLib(t, dirPath)

	globalFile, err := os.CreateTemp(dirPath, "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(globalTemplate)
	require.NoError(t, err)
	require.NoError(t, globalFile.Close())

	teamName := uuid.NewString()
	teamFile, err := os.CreateTemp(dirPath, "*.yml")
	require.NoError(t, err)
	_, err = fmt.Fprintf(teamFile, teamTemplate, dirPath, teamName)
	require.NoError(t, err)
	require.NoError(t, teamFile.Close())

	t.Setenv("FLEET_URL", s.Server.URL)
	testing_utils.StartSoftwareInstallerServer(t)

	firstRunOut := fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(),
		"-f", globalFile.Name(), "-f", teamFile.Name(),
	})
	s.assertRealRunOutput(t, firstRunOut)
	require.Contains(t, firstRunOut, "set icons on 1 software title")

	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)

	titles, _, _, err := s.DS.ListSoftwareTitles(ctx,
		fleet.SoftwareTitleListOptions{TeamID: &team.ID},
		fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)
	require.Len(t, titles, 1)

	var storageID string
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &storageID,
			"SELECT storage_id FROM software_title_icons WHERE team_id = ? AND software_title_id = ?",
			team.ID, titles[0].ID)
	})
	require.NotEmpty(t, storageID)

	iconPath := filepath.Join(s.iconDir, "software-title-icons", storageID)
	info, err := os.Stat(iconPath)
	require.NoError(t, err)
	originalSize := info.Size()
	require.Positive(t, originalSize)

	// Truncate the bytes on disk while leaving the icon row intact.
	require.NoError(t, os.Truncate(iconPath, 0))

	// A second gitops run with the unchanged YAML silently no-ops because
	// the planner short-circuits before any API call. This pins down that
	// known limitation; the recovery below is what restores the icon.
	secondRunOut := fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(),
		"-f", globalFile.Name(), "-f", teamFile.Name(),
	})
	s.assertRealRunOutput(t, secondRunOut)
	require.Contains(t, secondRunOut, "set icons on 0 software titles")
	info, err = os.Stat(iconPath)
	require.NoError(t, err)
	require.Equal(t, int64(0), info.Size())

	// Recovery: clearing storage_id forces a hash mismatch and re-upload
	// on the next run.
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			"UPDATE software_title_icons SET storage_id = '' WHERE team_id = ? AND software_title_id = ?",
			team.ID, titles[0].ID)
		return err
	})

	thirdRunOut := fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(),
		"-f", globalFile.Name(), "-f", teamFile.Name(),
	})
	s.assertRealRunOutput(t, thirdRunOut)
	require.Contains(t, thirdRunOut, "set icons on 1 software title")

	info, err = os.Stat(iconPath)
	require.NoError(t, err)
	require.Equal(t, originalSize, info.Size())
}

// TestGitOpsIconUpdateRecoversWhenBytesAreMissing exercises the gitops
// client's fallback from a metadata-only icon update to a full upload
// when the server reports the bytes for a known hash are missing. Two
// titles in the same team share an icon. After the first run we mutate
// one title's icon row to point at a hash with no bytes and truncate
// the real bytes; the next gitops run forces that title through the
// update path with a hash whose bytes are missing, and the client must
// recover by re-uploading.
func (s *enterpriseIntegrationGitopsTestSuite) TestGitOpsIconUpdateRecoversWhenBytesAreMissing() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	const (
		globalTemplate = `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`

		teamTemplate = `
controls:
software:
  packages:
    - url: ${SOFTWARE_INSTALLER_URL}/ruby.deb
      icon:
        path: %s/testdata/gitops/lib/icon.png
    - url: ${SOFTWARE_INSTALLER_URL}/vim.deb
      icon:
        path: %s/testdata/gitops/lib/icon.png
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
`
	)

	_, currentFile, _, ok := runtime.Caller(0)
	require.True(t, ok, "failed to get runtime caller info")
	dirPath := filepath.Dir(currentFile)
	dirPath = filepath.Join(dirPath, "../../fleetctl")
	dirPath, err := filepath.Abs(filepath.Clean(dirPath))
	require.NoError(t, err)
	dirPath = copyGitOpsLib(t, dirPath)

	globalFile, err := os.CreateTemp(dirPath, "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(globalTemplate)
	require.NoError(t, err)
	require.NoError(t, globalFile.Close())

	teamName := uuid.NewString()
	teamFile, err := os.CreateTemp(dirPath, "*.yml")
	require.NoError(t, err)
	_, err = fmt.Fprintf(teamFile, teamTemplate, dirPath, dirPath, teamName)
	require.NoError(t, err)
	require.NoError(t, teamFile.Close())

	t.Setenv("FLEET_URL", s.Server.URL)
	testing_utils.StartSoftwareInstallerServer(t)

	firstRunOut := fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(),
		"-f", globalFile.Name(), "-f", teamFile.Name(),
	})
	s.assertRealRunOutput(t, firstRunOut)
	require.Contains(t, firstRunOut, "set icons on 2 software titles")

	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)

	titles, _, _, err := s.DS.ListSoftwareTitles(ctx,
		fleet.SoftwareTitleListOptions{TeamID: &team.ID},
		fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)
	require.Len(t, titles, 2)

	var storageIDs []string
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &storageIDs,
			"SELECT DISTINCT storage_id FROM software_title_icons WHERE team_id = ?", team.ID)
	})
	require.Len(t, storageIDs, 1)
	storageID := storageIDs[0]

	iconPath := filepath.Join(s.iconDir, "software-title-icons", storageID)
	info, err := os.Stat(iconPath)
	require.NoError(t, err)
	originalSize := info.Size()
	require.Positive(t, originalSize)

	// Force divergence: redirect one title's icon row to a fake hash
	// (no bytes will exist at that storage id) and truncate the real
	// bytes so the integrity check on the genuine hash also fails. On
	// the next gitops run, the title with the fake storage_id will be
	// routed through IconsToUpdate (its server hash differs from the
	// local hash, but the local hash is in UploadedHashes from the
	// other title's row), and the server will refuse the metadata-only
	// update because the bytes for the local hash are gone.
	const fakeHash = "deadbeef0000000000000000000000000000000000000000000000000000beef"
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			"UPDATE software_title_icons SET storage_id = ? WHERE team_id = ? AND software_title_id = ?",
			fakeHash, team.ID, titles[0].ID)
		return err
	})
	require.NoError(t, os.Truncate(iconPath, 0))

	secondRunOut := fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(),
		"-f", globalFile.Name(), "-f", teamFile.Name(),
	})
	s.assertRealRunOutput(t, secondRunOut)

	info, err = os.Stat(iconPath)
	require.NoError(t, err)
	require.Equal(t, originalSize, info.Size())

	var afterStorageIDs []string
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &afterStorageIDs,
			"SELECT DISTINCT storage_id FROM software_title_icons WHERE team_id = ?", team.ID)
	})
	require.Len(t, afterStorageIDs, 1)
	require.Equal(t, storageID, afterStorageIDs[0])
}

// TestGitOpsTeamLabels tests operations around team labels
func (s *enterpriseIntegrationGitopsTestSuite) TestGitOpsTeamLabels() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetCfg := s.createFleetctlConfig(t, user)

	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)

	// -----------------------------------------------------------------
	// First, let's validate that we can add labels to the global scope
	// -----------------------------------------------------------------
	require.NoError(t, os.WriteFile(globalFile.Name(), []byte(`
agent_options:
controls:
org_settings:
  secrets:
  - secret: test_secret
policies:
reports:
labels:
  - name: global-label-one
    label_membership_type: dynamic
    query: SELECT 1
  - name: global-label-two
    label_membership_type: dynamic
    query: SELECT 1
`), 0o644))

	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetCfg.Name(), "-f", globalFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetCfg.Name(), "-f", globalFile.Name()}))

	expected := make(map[string]uint)
	expected["global-label-one"] = 0
	expected["global-label-two"] = 0

	got := labelTeamIDResult(t, s, ctx)

	require.True(t, maps.Equal(expected, got))

	// ---------------------------------------------------------------
	// Now, let's validate that we can add and remove labels in a team
	// ---------------------------------------------------------------
	// TeamOne already exists
	teamOneName := uuid.NewString()
	teamOne, err := s.DS.NewTeam(context.Background(), &fleet.Team{Name: teamOneName})
	require.NoError(t, err)

	teamOneFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(teamOneFile.Name(), fmt.Appendf(nil,
		`
controls:
software:
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
labels:
  - name: team-one-label-one
    label_membership_type: dynamic
    query: SELECT 2
  - name: team-one-label-two
    label_membership_type: dynamic
    query: SELECT 3
`, teamOneName), 0o644))

	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetCfg.Name(), "-f", teamOneFile.Name(), "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetCfg.Name(), "-f", teamOneFile.Name()}))

	got = labelTeamIDResult(t, s, ctx)

	expected = make(map[string]uint)
	expected["global-label-one"] = 0
	expected["global-label-two"] = 0
	expected["team-one-label-one"] = teamOne.ID
	expected["team-one-label-two"] = teamOne.ID

	require.True(t, maps.Equal(expected, got))

	// Try removing one label from teamOne
	require.NoError(t, os.WriteFile(teamOneFile.Name(), fmt.Appendf(nil,
		`
controls:
software:
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
labels:
  - name: team-one-label-one
    label_membership_type: dynamic
    query: SELECT 2
`, teamOneName), 0o644))

	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetCfg.Name(), "-f", globalFile.Name(), "-f", teamOneFile.Name()}))

	expected = make(map[string]uint)
	expected["global-label-one"] = 0
	expected["global-label-two"] = 0
	expected["team-one-label-one"] = teamOne.ID

	got = labelTeamIDResult(t, s, ctx)

	require.True(t, maps.Equal(expected, got))

	// ------------------------------------------------
	// Finally, let's validate that we can move labels around
	// ------------------------------------------------
	require.NoError(t, os.WriteFile(globalFile.Name(), []byte(`
agent_options:
controls:
org_settings:
  secrets:
  - secret: test_secret
policies:
reports:
labels:
  - name: global-label-one
    label_membership_type: dynamic
    query: SELECT 1

`), 0o644))

	require.NoError(t, os.WriteFile(teamOneFile.Name(), fmt.Appendf(nil,

		`
controls:
software:
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
labels:
  - name: team-one-label-two
    label_membership_type: dynamic
    query: SELECT 3
  - name: global-label-two
    label_membership_type: dynamic
    query: SELECT 1
`, teamOneName), 0o644))

	teamTwoName := uuid.NewString()
	teamTwoFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(teamTwoFile.Name(), fmt.Appendf(nil, `
controls:
software:
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret2"}]
labels:
  - name: team-one-label-one
    label_membership_type: dynamic
    query: SELECT 2
`, teamTwoName), 0o644))

	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetCfg.Name(), "-f", globalFile.Name(), "-f", teamOneFile.Name(), "-f", teamTwoFile.Name(), "--dry-run"}))

	// One pass reaches the final state, and a second pass changes nothing.
	for range 2 {
		s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetCfg.Name(), "-f", globalFile.Name(), "-f", teamOneFile.Name(), "-f", teamTwoFile.Name()}))

		teamTwo, err := s.DS.TeamByName(ctx, teamTwoName)
		require.NoError(t, err)

		got = labelTeamIDResult(t, s, ctx)

		expected = make(map[string]uint)
		expected["global-label-one"] = 0
		expected["team-one-label-two"] = teamOne.ID
		expected["global-label-two"] = teamOne.ID
		expected["team-one-label-one"] = teamTwo.ID

		require.Equal(t, expected, got)
	}
	teamTwo, err := s.DS.TeamByName(ctx, teamTwoName)
	require.NoError(t, err)

	// ------------------------------------------------
	// Fleets can share label names, but not with global labels
	// ------------------------------------------------
	writeTeamFile := func(file *os.File, teamName, secret string, labelNames ...string) {
		var labels strings.Builder
		for _, name := range labelNames {
			fmt.Fprintf(&labels, "  - name: %s\n    label_membership_type: dynamic\n    query: SELECT 1\n", name)
		}
		require.NoError(t, os.WriteFile(file.Name(), fmt.Appendf(nil, `
controls:
software:
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"%s"}]
labels:
%s`, teamName, secret, labels.String()), 0o644))
	}
	writeGlobalFile := func(labelNames ...string) {
		var labels strings.Builder
		for _, name := range labelNames {
			fmt.Fprintf(&labels, "  - name: %s\n    label_membership_type: dynamic\n    query: SELECT 1\n", name)
		}
		require.NoError(t, os.WriteFile(globalFile.Name(), fmt.Appendf(nil, `
agent_options:
controls:
org_settings:
  secrets:
  - secret: test_secret
policies:
reports:
labels:
%s`, labels.String()), 0o644))
	}
	sharedLabelTeams := func() []uint {
		var teamIDs []uint
		mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &teamIDs, "SELECT COALESCE(team_id, 0) FROM labels WHERE name LIKE 'shared-label%' ORDER BY 1")
		})
		return teamIDs
	}
	runAll := func() {
		s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetCfg.Name(), "-f", globalFile.Name(), "-f", teamOneFile.Name(), "-f", teamTwoFile.Name()}))
	}

	writeGlobalFile("global-label-one")
	writeTeamFile(teamOneFile, teamOneName, "enroll_secret", "team-one-label-two", "global-label-two", "shared-label")
	writeTeamFile(teamTwoFile, teamTwoName, "enroll_secret2", "team-one-label-one", "shared-label")
	runAll()
	require.Equal(t, []uint{teamOne.ID, teamTwo.ID}, sharedLabelTeams())

	// Removing it from one fleet leaves the other fleet's label alone.
	writeTeamFile(teamOneFile, teamOneName, "enroll_secret", "team-one-label-two", "global-label-two")
	runAll()
	require.Equal(t, []uint{teamTwo.ID}, sharedLabelTeams())

	// A global label can't use a name a fleet still has.
	writeGlobalFile("global-label-one", "shared-label")
	_, err = fleetctltest.RunAppNoChecks([]string{"gitops", "--config", fleetCfg.Name(), "-f", globalFile.Name(), "-f", teamOneFile.Name(), "-f", teamTwoFile.Name()})
	require.ErrorContains(t, err, fleet.LabelNameInUseByFleetsErrMsg)
	require.Equal(t, []uint{teamTwo.ID}, sharedLabelTeams())

	// Moving the name to the global level from both fleets at once takes one pass and leaves nothing behind.
	writeGlobalFile("global-label-one")
	writeTeamFile(teamOneFile, teamOneName, "enroll_secret", "team-one-label-two", "global-label-two", "shared-label")
	runAll()
	require.Equal(t, []uint{teamOne.ID, teamTwo.ID}, sharedLabelTeams())
	writeGlobalFile("global-label-one", "shared-label")
	writeTeamFile(teamOneFile, teamOneName, "enroll_secret", "team-one-label-two", "global-label-two")
	writeTeamFile(teamTwoFile, teamTwoName, "enroll_secret2", "team-one-label-one")
	runAll()
	require.Equal(t, []uint{0}, sharedLabelTeams())

	// And back to both fleets.
	writeGlobalFile("global-label-one")
	writeTeamFile(teamOneFile, teamOneName, "enroll_secret", "team-one-label-two", "global-label-two", "shared-label")
	writeTeamFile(teamTwoFile, teamTwoName, "enroll_secret2", "team-one-label-one", "shared-label")
	runAll()
	require.Equal(t, []uint{teamOne.ID, teamTwo.ID}, sharedLabelTeams())
}

// Tests a gitops setup where every team runs from an independent repo. Multiple repos are simulated by
// writing a global file into multiple directories.
func (s *enterpriseIntegrationGitopsTestSuite) TestGitOpsTeamLabelsMultipleRepos() {
	t := s.T()
	ctx := context.Background()

	var users []fleet.User
	var cfgPaths []*os.File
	var reposDir []string

	for range 2 {
		user := s.createGitOpsUser(t)
		users = append(users, user)

		cfg := s.createFleetctlConfig(t, user)
		cfgPaths = append(cfgPaths, cfg)

		repoDir := t.TempDir()
		require.NoError(t, os.WriteFile(path.Join(repoDir, "default.yml"), []byte(`
controls:
software:
reports:
policies:
agent_options:
labels:
org_settings:
  secrets: [{"secret":"$FLEET_GLOBAL_ENROLL_SECRET"}]
`), 0o644))
		reposDir = append(reposDir, repoDir)
	}

	// Set the required environment variables
	t.Setenv("FLEET_URL", s.Server.URL)
	t.Setenv("FLEET_GLOBAL_ENROLL_SECRET", "global_enroll_secret")
	t.Setenv("FLEET_WORKSTATIONS_ENROLL_SECRET", "workstations_enroll_secret")
	t.Setenv("FLEET_WORKSTATIONS_CANARY_ENROLL_SECRET", "workstations_canary_enroll_secret")

	type tmplParams struct {
		Name    string
		Queries string
		Labels  string
	}
	teamCfgTmpl, err := template.New("t1").Parse(`
controls:
software:
reports:{{ .Queries }}
policies:
labels:{{ .Labels }}
agent_options:
name:{{ .Name }}
settings:
  secrets: [{"secret":"{{ .Name}}_secret"}]
`)
	require.NoError(t, err)

	// --------------------------------------------------
	// First, lets simulate adding a new team per repo
	// --------------------------------------------------
	for i, repo := range reposDir {
		globalFile := path.Join(repo, "default.yml")

		newTeamCfgFile, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)

		require.NoError(t, teamCfgTmpl.Execute(newTeamCfgFile, tmplParams{
			Name:    fmt.Sprintf(" team-%d", i),
			Queries: fmt.Sprintf("\n  - name: query-%d\n    query: SELECT 1", i),
			Labels:  fmt.Sprintf("\n  - name: label-%d\n    label_membership_type: dynamic\n    query: SELECT 1", i),
		}))

		args := []string{"gitops", "--config", cfgPaths[i].Name(), "-f", globalFile, "-f", newTeamCfgFile.Name()}
		s.assertRealRunOutputWithDeprecation(t, fleetctltest.RunAppForTest(t, args), true)
	}

	for i, user := range users {
		team, err := s.DS.TeamByName(ctx, fmt.Sprintf("team-%d", i))
		require.NoError(t, err)
		require.NotNil(t, team)

		queries, _, _, _, err := s.DS.ListQueries(ctx, fleet.ListQueryOptions{TeamID: &team.ID})
		require.NoError(t, err)
		require.Len(t, queries, 1)
		require.Equal(t, fmt.Sprintf("query-%d", i), queries[0].Name)
		require.Equal(t, "SELECT 1", queries[0].Query)
		require.NotNil(t, queries[0].TeamID)
		require.Equal(t, *queries[0].TeamID, team.ID)
		require.NotNil(t, queries[0].AuthorID)
		require.Equal(t, *queries[0].AuthorID, user.ID)

		labelName := fmt.Sprintf("label-%d", i)
		labels, err := s.DS.LabelsByName(ctx, []string{labelName}, fleet.TeamFilter{User: &fleet.User{ID: user.ID}})
		require.NoError(t, err)
		label := labels[labelName]
		require.NotNil(t, label)
		require.NotNil(t, label.TeamID)
		require.Equal(t, *label.TeamID, team.ID)
		require.NotNil(t, label.AuthorID)
		require.Equal(t, *label.AuthorID, user.ID)
	}

	// -----------------------------------------------------------------
	// Then, lets simulate a mutation by dropping the labels on team one
	// -----------------------------------------------------------------
	for i, repo := range reposDir {
		globalFile := path.Join(repo, "default.yml")

		newTeamCfgFile, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)

		params := tmplParams{
			Name:    fmt.Sprintf(" team-%d", i),
			Queries: fmt.Sprintf("\n  - name: query-%d\n    query: SELECT 1", i),
		}
		if i != 0 {
			params.Labels = fmt.Sprintf("\n  - name: label-%d\n    label_membership_type: dynamic\n    query: SELECT 1", i)
		}

		require.NoError(t, teamCfgTmpl.Execute(newTeamCfgFile, params))

		args := []string{"gitops", "--config", cfgPaths[i].Name(), "-f", globalFile, "-f", newTeamCfgFile.Name()}
		s.assertRealRunOutputWithDeprecation(t, fleetctltest.RunAppForTest(t, args), true)
	}

	for i, user := range users {
		team, err := s.DS.TeamByName(ctx, fmt.Sprintf("team-%d", i))
		require.NoError(t, err)
		require.NotNil(t, team)

		queries, _, _, _, err := s.DS.ListQueries(ctx, fleet.ListQueryOptions{TeamID: &team.ID})
		require.NoError(t, err)
		require.Len(t, queries, 1)
		require.Equal(t, fmt.Sprintf("query-%d", i), queries[0].Name)
		require.Equal(t, "SELECT 1", queries[0].Query)
		require.NotNil(t, queries[0].TeamID)
		require.Equal(t, *queries[0].TeamID, team.ID)
		require.NotNil(t, queries[0].AuthorID)
		require.Equal(t, *queries[0].AuthorID, user.ID)

		labelName := fmt.Sprintf("label-%d", i)
		labels, err := s.DS.LabelsByName(ctx, []string{labelName}, fleet.TeamFilter{User: &fleet.User{ID: user.ID}})
		require.NoError(t, err)
		label := labels[labelName]
		if i == 0 {
			require.Nil(t, label)
		} else {
			require.NotNil(t, label)
			require.NotNil(t, label.TeamID)
			require.Equal(t, *label.TeamID, team.ID)
			require.NotNil(t, label.AuthorID)
			require.Equal(t, *label.AuthorID, user.ID)
		}
	}
}

func labelTeamIDResult(t *testing.T, s *enterpriseIntegrationGitopsTestSuite, ctx context.Context) map[string]uint {
	type labelResult struct {
		Name   string `db:"name"`
		TeamID *uint  `db:"team_id"`
	}
	var result []labelResult
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		require.NoError(t, sqlx.SelectContext(ctx, q, &result, "SELECT name, team_id FROM labels WHERE label_type = 0"))
		return nil
	})
	got := make(map[string]uint)
	for _, r := range result {
		var teamID uint
		if r.TeamID != nil {
			teamID = *r.TeamID
		}
		got[r.Name] = teamID
	}
	return got
}

// captureLabelActivities replaces the suite's activity mock with a recorder.
// It returns a function that returns and resets the captured label activities.
// Cleanup restores the previous NewActivityFunc.
func (s *enterpriseIntegrationGitopsTestSuite) captureLabelActivities(t *testing.T) func() []activity_api.ActivityDetails {
	t.Helper()
	require.NotNil(t, s.activityMock, "activity mock should be wired up via TestServerOpts.ActivityMock")
	prev := s.activityMock.NewActivityFunc
	var (
		mu       sync.Mutex
		captured []activity_api.ActivityDetails
	)
	s.activityMock.NewActivityFunc = func(ctx context.Context, user *activity_api.User, a activity_api.ActivityDetails) error {
		switch a.(type) {
		case fleet.ActivityTypeCreatedLabel, fleet.ActivityTypeEditedLabel, fleet.ActivityTypeDeletedLabel:
			mu.Lock()
			captured = append(captured, a)
			mu.Unlock()
		}
		if prev != nil {
			return prev(ctx, user, a)
		}
		return nil
	}
	t.Cleanup(func() { s.activityMock.NewActivityFunc = prev })

	return func() []activity_api.ActivityDetails {
		mu.Lock()
		defer mu.Unlock()
		out := captured
		captured = nil
		return out
	}
}

func (s *enterpriseIntegrationGitopsTestSuite) TestGitOpsLabelActivities() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetCfg := s.createFleetctlConfig(t, user)

	teamName := uuid.NewString()
	_, err := s.DS.NewTeam(ctx, &fleet.Team{Name: teamName})
	require.NoError(t, err)

	// Hosts to assign to the manual label in later phases.
	for _, h := range []string{"label-act-host-1", "label-act-host-2"} {
		_, err := s.DS.NewHost(ctx, &fleet.Host{
			UUID:           h,
			Hostname:       h,
			Platform:       "linux",
			HardwareSerial: h,
		})
		require.NoError(t, err)
	}

	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)

	writeGlobal := func(body string) {
		require.NoError(t, os.WriteFile(globalFile.Name(), []byte(`
agent_options:
controls:
org_settings:
  secrets:
  - secret: test_secret
policies:
reports:
labels:
`+body), 0o644))
	}
	writeTeam := func(body string) {
		require.NoError(t, os.WriteFile(teamFile.Name(), fmt.Appendf(nil, `
controls:
software:
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
labels:
%s`, teamName, body), 0o644))
	}
	apply := func() {
		s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{
			"gitops", "--config", fleetCfg.Name(),
			"-f", globalFile.Name(), "-f", teamFile.Name(),
		}))
	}

	flush := s.captureLabelActivities(t)

	// Phase 1: initial apply creates one global and one team label.
	writeGlobal(`  - name: lbl-global
    description: original-global
    label_membership_type: dynamic
    query: SELECT 1
`)
	writeTeam(`  - name: lbl-team
    description: original-team
    label_membership_type: dynamic
    query: SELECT 2
`)
	apply()
	got := flush()
	require.Len(t, got, 2, "expected created_label for global + team")

	byName := map[string]fleet.ActivityTypeCreatedLabel{}
	for _, a := range got {
		c, ok := a.(fleet.ActivityTypeCreatedLabel)
		require.True(t, ok, "expected created_label, got %T", a)
		byName[c.Name] = c
	}
	require.Contains(t, byName, "lbl-global")
	require.Contains(t, byName, "lbl-team")
	require.Nil(t, byName["lbl-global"].FleetID, "global label should have nil fleet_id")
	require.NotNil(t, byName["lbl-team"].FleetID, "team label should have a fleet_id")
	require.NotNil(t, byName["lbl-team"].FleetName)
	require.Equal(t, teamName, *byName["lbl-team"].FleetName)

	// Phase 2: re-apply identical specs — no activity should fire.
	apply()
	require.Empty(t, flush(), "no-op apply should produce no activity")

	// Phase 3: edit the global label's description and the team label's query.
	writeGlobal(`  - name: lbl-global
    description: edited-global
    label_membership_type: dynamic
    query: SELECT 1
`)
	writeTeam(`  - name: lbl-team
    description: original-team
    label_membership_type: dynamic
    query: SELECT 99
`)
	apply()
	got = flush()
	require.Len(t, got, 2, "expected edited_label for both edits")
	editedNames := map[string]struct{}{}
	for _, a := range got {
		e, ok := a.(fleet.ActivityTypeEditedLabel)
		require.True(t, ok, "expected edited_label, got %T", a)
		editedNames[e.Name] = struct{}{}
	}
	require.Contains(t, editedNames, "lbl-global")
	require.Contains(t, editedNames, "lbl-team")

	// Phase 4: change lbl-global from dynamic to manual (membership_type swap)
	// and assign one host. Should emit a single edited_label for lbl-global.
	writeGlobal(`  - name: lbl-global
    description: edited-global
    label_membership_type: manual
    hosts:
      - label-act-host-1
`)
	writeTeam(`  - name: lbl-team
    description: original-team
    label_membership_type: dynamic
    query: SELECT 99
`)
	apply()
	got = flush()
	require.Len(t, got, 1, "expected edited_label for membership_type change")
	e, ok := got[0].(fleet.ActivityTypeEditedLabel)
	require.True(t, ok, "expected edited_label, got %T", got[0])
	require.Equal(t, "lbl-global", e.Name)

	// Phase 5: extend the manual label's host list. Should emit a single
	// edited_label even though all other fields stayed the same.
	writeGlobal(`  - name: lbl-global
    description: edited-global
    label_membership_type: manual
    hosts:
      - label-act-host-1
      - label-act-host-2
`)
	apply()
	got = flush()
	require.Len(t, got, 1, "expected edited_label for host list change")
	e, ok = got[0].(fleet.ActivityTypeEditedLabel)
	require.True(t, ok, "expected edited_label, got %T", got[0])
	require.Equal(t, "lbl-global", e.Name)

	// Phase 5b: re-apply same host list — must be a no-op.
	apply()
	require.Empty(t, flush(), "no-op host list should produce no activity")

	// Phase 6: add a host_vitals label alongside the existing labels.
	writeGlobal(`  - name: lbl-global
    description: edited-global
    label_membership_type: manual
    hosts:
      - label-act-host-1
      - label-act-host-2
  - name: lbl-host-vitals
    description: vitals-label
    label_membership_type: host_vitals
    criteria:
      vital: end_user_idp_group
      value: original-group
`)
	apply()
	got = flush()
	require.Len(t, got, 1, "expected created_label for host_vitals label")
	c, ok := got[0].(fleet.ActivityTypeCreatedLabel)
	require.True(t, ok, "expected created_label, got %T", got[0])
	require.Equal(t, "lbl-host-vitals", c.Name)

	// Phase 7: update the host_vitals criteria — should emit edited_label.
	writeGlobal(`  - name: lbl-global
    description: edited-global
    label_membership_type: manual
    hosts:
      - label-act-host-1
      - label-act-host-2
  - name: lbl-host-vitals
    description: vitals-label
    label_membership_type: host_vitals
    criteria:
      vital: end_user_idp_group
      value: updated-group
`)
	apply()
	got = flush()
	require.Len(t, got, 1, "expected edited_label for criteria change")
	e, ok = got[0].(fleet.ActivityTypeEditedLabel)
	require.True(t, ok, "expected edited_label, got %T", got[0])
	require.Equal(t, "lbl-host-vitals", e.Name)

	// Phase 7b: re-apply the same criteria — must be a no-op.
	apply()
	require.Empty(t, flush(), "no-op criteria re-apply should produce no activity")

	// Phase 8: remove all labels from the spec — gitops issues delete calls
	// per name, which should each emit a deleted_label activity.
	writeGlobal("")
	writeTeam("")
	apply()
	got = flush()
	require.Len(t, got, 3, "expected deleted_label for all three labels")
	deletedNames := map[string]struct{}{}
	for _, a := range got {
		d, ok := a.(fleet.ActivityTypeDeletedLabel)
		require.True(t, ok, "expected deleted_label, got %T", a)
		deletedNames[d.Name] = struct{}{}
	}
	require.Contains(t, deletedNames, "lbl-global")
	require.Contains(t, deletedNames, "lbl-team")
	require.Contains(t, deletedNames, "lbl-host-vitals")
}

// captureDeletedPolicyActivities replaces the suite's activity mock with a
// recorder for deleted_policy activities. It returns a function that returns
// and resets the captured activities. Cleanup restores the previous
// NewActivityFunc.
func (s *enterpriseIntegrationGitopsTestSuite) captureDeletedPolicyActivities(t *testing.T) func() []fleet.ActivityTypeDeletedPolicy {
	t.Helper()
	require.NotNil(t, s.activityMock, "activity mock should be wired up via TestServerOpts.ActivityMock")
	prev := s.activityMock.NewActivityFunc
	var (
		mu       sync.Mutex
		captured []fleet.ActivityTypeDeletedPolicy
	)
	s.activityMock.NewActivityFunc = func(ctx context.Context, user *activity_api.User, a activity_api.ActivityDetails) error {
		if d, ok := a.(fleet.ActivityTypeDeletedPolicy); ok {
			mu.Lock()
			captured = append(captured, d)
			mu.Unlock()
		}
		if prev != nil {
			return prev(ctx, user, a)
		}
		return nil
	}
	t.Cleanup(func() { s.activityMock.NewActivityFunc = prev })

	return func() []fleet.ActivityTypeDeletedPolicy {
		mu.Lock()
		defer mu.Unlock()
		out := captured
		captured = nil
		return out
	}
}

// setupDarwinFMA inserts a darwin FMA record and starts a per-FMA installer
// server. Returns the slug and the installer server URL. The caller is
// responsible for wiring a manifest server (FLEET_DEV_MAINTAINED_APPS_BASE_URL)
// that serves a manifest for /<slug>.json — calling this helper twice within
// the same test requires a single combined manifest server because
// dev_mode.SetOverride only supports one base URL at a time.
func (s *enterpriseIntegrationGitopsTestSuite) setupDarwinFMA(t *testing.T) (slug, installerURL string) {
	t.Helper()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	slug = fmt.Sprintf("foo%s/darwin", suffix)
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(t.Context(),
			`INSERT INTO fleet_maintained_apps (name, slug, platform, unique_identifier)
			 VALUES (?, ?, 'darwin', ?)`, "foo"+suffix, slug, "com.example.foo"+suffix)
		return err
	})

	installerServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("foo"))
	}))
	t.Cleanup(installerServer.Close)
	return slug, installerServer.URL
}

func (s *enterpriseIntegrationGitopsTestSuite) TestGitOpsPatchPolicyOptions() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)
	t.Setenv("FLEET_URL", s.Server.URL)

	slug, installer := s.setupDarwinFMA(t)
	teamName := uuid.NewString()

	manifestServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+slug+".json" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(ma.FMAManifestFile{
			Versions: []*ma.FMAManifestApp{{
				Version:            "1.0",
				Queries:            ma.FMAQueries{Exists: "SELECT 1 FROM osquery_info;"},
				InstallerURL:       installer + "/foo.pkg",
				InstallScriptRef:   "fooscript",
				UninstallScriptRef: "fooscript",
				SHA256:             "no_check", // See ma.noCheckHash
			}},
			Refs: map[string]string{"fooscript": "echo hello"},
		})
	}))
	t.Cleanup(manifestServer.Close)
	dev_mode.SetOverride("FLEET_DEV_MAINTAINED_APPS_BASE_URL", manifestServer.URL, t)

	const globalConfig = `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`
	globalFile := filepath.Join(t.TempDir(), "global.yml")
	require.NoError(t, os.WriteFile(globalFile, []byte(globalConfig), 0o644))
	teamFile := filepath.Join(t.TempDir(), "team.yml")

	teamCfg := func(policyBody string) string {
		return fmt.Sprintf(`
controls:
software:
  fleet_maintained_apps:
    - slug: %s
policies:
%s
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
reports:
`, slug, policyBody, teamName)
	}
	apply := func(policyBody string) {
		require.NoError(t, os.WriteFile(teamFile, []byte(teamCfg(policyBody)), 0o644))
		s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{
			"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", teamFile,
		}))
	}

	// patch_when_closed with continuous_automations omitted: applies and auto-sets it on.
	pwcOmittedCA := fmt.Sprintf(`  - name: patch-policy
    type: patch
    fleet_maintained_app_slug: %s
    patch_when_closed: true`, slug)
	apply(pwcOmittedCA)

	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)
	pols, err := s.DS.ListMergedTeamPolicies(ctx, team.ID, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, pols, 1)
	require.Equal(t, "patch-policy", pols[0].Name)
	require.True(t, pols[0].PatchWhenClosed, "patch_when_closed should persist")
	require.True(t, pols[0].ContinuousAutomationsEnabled, "continuous automations should be auto-set on")
	firstID := pols[0].ID

	// Re-applying the same config is a no-op: the policy keeps its ID and flags.
	apply(pwcOmittedCA)
	pols, err = s.DS.ListMergedTeamPolicies(ctx, team.ID, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, pols, 1)
	require.Equal(t, firstID, pols[0].ID, "re-apply should be a no-op")
	require.True(t, pols[0].PatchWhenClosed)
	require.True(t, pols[0].ContinuousAutomationsEnabled)

	// Switching the same policy to notify_before_patching flips both flags and keeps
	// continuous automations auto-set on.
	apply(fmt.Sprintf(`  - name: patch-policy
    type: patch
    fleet_maintained_app_slug: %s
    notify_before_patching: true`, slug))
	pols, err = s.DS.ListMergedTeamPolicies(ctx, team.ID, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, pols, 1)
	require.Equal(t, firstID, pols[0].ID)
	require.True(t, pols[0].NotifyBeforePatching, "notify_before_patching should persist")
	require.False(t, pols[0].PatchWhenClosed, "patch_when_closed should be cleared")
	require.True(t, pols[0].ContinuousAutomationsEnabled)

	// An explicit continuous_automations_enabled: false is rejected end-to-end.
	require.NoError(t, os.WriteFile(teamFile, []byte(teamCfg(fmt.Sprintf(`  - name: patch-policy
    type: patch
    fleet_maintained_app_slug: %s
    continuous_automations_enabled: false
    patch_when_closed: true`, slug))), 0o644))
	fleetctltest.RunAppCheckErr(t, []string{
		"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", teamFile,
	}, `If "patch_when_closed" is true, "continuous_automations_enabled" can't be set to false.`)
}

func (s *enterpriseIntegrationGitopsTestSuite) TestGitOpsPatchDeadlineSettings() {
	t := s.T()
	ctx := t.Context()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)
	t.Setenv("FLEET_URL", s.Server.URL)

	var (
		mu     sync.Mutex
		edited int
	)
	prev := s.activityMock.NewActivityFunc
	s.activityMock.NewActivityFunc = func(ctx context.Context, u *activity_api.User, a activity_api.ActivityDetails) error {
		if a.ActivityName() == "edited_patch_deadline_settings" {
			mu.Lock()
			edited++
			mu.Unlock()
		}
		if prev != nil {
			return prev(ctx, u, a)
		}
		return nil
	}
	t.Cleanup(func() { s.activityMock.NewActivityFunc = prev })
	takeEdited := func() int {
		mu.Lock()
		defer mu.Unlock()
		n := edited
		edited = 0
		return n
	}

	dir := t.TempDir()
	globalFile := filepath.Join(dir, "global.yml")
	require.NoError(t, os.WriteFile(globalFile, []byte(`
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`), 0o644))

	teamName := uuid.NewString()
	teamFile := filepath.Join(dir, "team.yml")
	noTeamFile := filepath.Join(dir, "unassigned.yml")
	writeFiles := func(softwareBlock string) {
		require.NoError(t, os.WriteFile(teamFile, fmt.Appendf(nil, `
controls:
%s
policies:
reports:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
`, softwareBlock, teamName), 0o644))
		require.NoError(t, os.WriteFile(noTeamFile, fmt.Appendf(nil, `name: Unassigned
controls:
policies:
%s
`, softwareBlock), 0o644))
	}
	run := func(extra ...string) string {
		args := append([]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", teamFile, "-f", noTeamFile}, extra...)
		return fleetctltest.RunAppForTest(t, args)
	}
	apply := func() { s.assertRealRunOutput(t, run()) }
	dryRun := func() string {
		out := run("--dry-run")
		s.assertDryRunOutput(t, out)
		return out
	}
	settingsFor := func(fleetID uint) (days []string, tm string) {
		got, err := s.DS.GetPatchDeadlineSettings(ctx, fleetID)
		require.NoError(t, err)
		return got.Days, got.Time
	}
	teamID := func() uint {
		tm, err := s.DS.TeamByName(ctx, teamName)
		require.NoError(t, err)
		return tm.ID
	}

	const (
		customSettings = `software:
  patch_deadline_settings:
    days: [monday, friday]
    time: "09:30"`
		emptySoftware = `software:`
	)
	defaultDays := []string{"tuesday"}

	// A dry run for a fleet that doesn't exist yet reports the settings and creates nothing.
	writeFiles(customSettings)
	out := dryRun()
	require.Contains(t, out, "would've set patch deadline settings for fleet "+teamName)
	_, err := s.DS.TeamByName(ctx, teamName)
	require.Error(t, err)
	_ = takeEdited()

	// Settings in the file apply to the fleet and to Unassigned.
	apply()
	days, tm := settingsFor(teamID())
	require.Equal(t, []string{"monday", "friday"}, days)
	require.Equal(t, "09:30", tm)
	days, tm = settingsFor(0)
	require.Equal(t, []string{"monday", "friday"}, days)
	require.Equal(t, "09:30", tm)
	require.Equal(t, 2, takeEdited())

	// Re-applying an unchanged file writes nothing, and a dry run reports nothing.
	apply()
	require.Zero(t, takeEdited())
	require.NotContains(t, dryRun(), "patch deadline settings")

	// A dry run reports a pending change and doesn't make it.
	writeFiles(`software:
  patch_deadline_settings:
    days: [wednesday]
    time: 08:15`)
	out = dryRun()
	require.Contains(t, out, "would've set patch deadline settings for fleet "+teamName)
	require.Contains(t, out, "would've set patch deadline settings for unassigned hosts")
	days, tm = settingsFor(teamID())
	require.Equal(t, []string{"monday", "friday"}, days)
	require.Equal(t, "09:30", tm)
	require.Zero(t, takeEdited())

	// An unquoted time applies.
	apply()
	days, tm = settingsFor(teamID())
	require.Equal(t, []string{"wednesday"}, days)
	require.Equal(t, "08:15", tm)
	_ = takeEdited()

	// With the software exception on and the key absent, settings stay as they are.
	appConf, err := s.DS.AppConfig(ctx)
	require.NoError(t, err)
	origExceptions := appConf.GitOpsConfig.Exceptions
	appConf.GitOpsConfig.Exceptions.Software = true
	require.NoError(t, s.DS.SaveAppConfig(ctx, appConf))
	t.Cleanup(func() {
		// t.Context() is already canceled when cleanups run.
		cfg, err := s.DS.AppConfig(context.Background())
		require.NoError(t, err)
		cfg.GitOpsConfig.Exceptions = origExceptions
		require.NoError(t, s.DS.SaveAppConfig(context.Background(), cfg))
	})
	writeFiles("")
	apply()
	days, tm = settingsFor(teamID())
	require.Equal(t, []string{"wednesday"}, days)
	require.Equal(t, "08:15", tm)
	days, tm = settingsFor(0)
	require.Equal(t, []string{"wednesday"}, days)
	require.Equal(t, "08:15", tm)
	require.Zero(t, takeEdited())

	// With the key present, the run fails with the exception error.
	writeFiles(customSettings)
	fleetctltest.RunAppCheckErr(t, []string{
		"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", teamFile,
	}, `"software" is excepted from GitOps management`)
	require.Zero(t, takeEdited())

	appConf, err = s.DS.AppConfig(ctx)
	require.NoError(t, err)
	appConf.GitOpsConfig.Exceptions = origExceptions
	require.NoError(t, s.DS.SaveAppConfig(ctx, appConf))

	// An empty software block resets the fleet and Unassigned to the default.
	writeFiles(emptySoftware)
	apply()
	days, tm = settingsFor(teamID())
	require.Equal(t, defaultDays, days)
	require.Equal(t, "17:00", tm)
	days, tm = settingsFor(0)
	require.Equal(t, defaultDays, days)
	require.Equal(t, "17:00", tm)
	require.Equal(t, 2, takeEdited())

	// An invalid block fails before any write.
	writeFiles(`software:
  patch_deadline_settings:
    days: [monday]
    time: 1700`)
	fleetctltest.RunAppCheckErr(t, []string{
		"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", teamFile, "-f", noTeamFile,
	}, `"time" must be wrapped in quotes`)
	days, tm = settingsFor(teamID())
	require.Equal(t, defaultDays, days)
	require.Equal(t, "17:00", tm)
	require.Zero(t, takeEdited())
}

func (s *enterpriseIntegrationGitopsTestSuite) TestGitOpsPatchDeadlinePolicy() {
	t := s.T()
	ctx := t.Context()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)
	t.Setenv("FLEET_URL", s.Server.URL)

	slug, installer := s.setupDarwinFMA(t)
	teamName := uuid.NewString()

	manifestServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+slug+".json" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(ma.FMAManifestFile{
			Versions: []*ma.FMAManifestApp{{
				Version:            "1.0",
				Queries:            ma.FMAQueries{Exists: "SELECT 1 FROM osquery_info;"},
				InstallerURL:       installer + "/foo.pkg",
				InstallScriptRef:   "fooscript",
				UninstallScriptRef: "fooscript",
				SHA256:             "no_check", // See ma.noCheckHash
			}},
			Refs: map[string]string{"fooscript": "echo hello"},
		})
	}))
	t.Cleanup(manifestServer.Close)
	dev_mode.SetOverride("FLEET_DEV_MAINTAINED_APPS_BASE_URL", manifestServer.URL, t)

	dir := t.TempDir()
	globalFile := filepath.Join(dir, "global.yml")
	require.NoError(t, os.WriteFile(globalFile, []byte(`
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`), 0o644))
	teamFile := filepath.Join(dir, "team.yml")
	require.NoError(t, os.WriteFile(teamFile, fmt.Appendf(nil, `
controls:
software:
  fleet_maintained_apps:
    - slug: %[1]s
policies:
  - name: deadline-policy
    type: patch
    fleet_maintained_app_slug: %[1]s
    patch_deadline: true
agent_options:
name: %[2]s
settings:
  secrets: [{"secret":"enroll_secret"}]
reports:
`, slug, teamName), 0o644))

	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", teamFile,
	}))

	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)
	pols, err := s.DS.ListMergedTeamPolicies(ctx, team.ID, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, pols, 1)
	require.True(t, pols[0].PatchDeadline)
	require.True(t, pols[0].ContinuousAutomationsEnabled, "continuous automations should be auto-set on")
}

func (s *enterpriseIntegrationGitopsTestSuite) TestPatchDeadlineRoundTrip() {
	t := s.T()
	ctx := t.Context()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)
	t.Setenv("FLEET_URL", s.Server.URL)

	var (
		mu     sync.Mutex
		edited int
	)
	prev := s.activityMock.NewActivityFunc
	s.activityMock.NewActivityFunc = func(ctx context.Context, u *activity_api.User, a activity_api.ActivityDetails) error {
		if a.ActivityName() == "edited_patch_deadline_settings" {
			mu.Lock()
			edited++
			mu.Unlock()
		}
		if prev != nil {
			return prev(ctx, u, a)
		}
		return nil
	}
	t.Cleanup(func() { s.activityMock.NewActivityFunc = prev })
	takeEdited := func() int {
		mu.Lock()
		defer mu.Unlock()
		n := edited
		edited = 0
		return n
	}

	slug, installer := s.setupDarwinFMA(t)
	manifestServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+slug+".json" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(ma.FMAManifestFile{
			Versions: []*ma.FMAManifestApp{{
				Version:            "1.0",
				Queries:            ma.FMAQueries{Exists: "SELECT 1 FROM osquery_info;"},
				InstallerURL:       installer + "/foo.pkg",
				InstallScriptRef:   "fooscript",
				UninstallScriptRef: "fooscript",
				SHA256:             "no_check", // See ma.noCheckHash
			}},
			Refs: map[string]string{"fooscript": "echo hello"},
		})
	}))
	t.Cleanup(manifestServer.Close)
	dev_mode.SetOverride("FLEET_DEV_MAINTAINED_APPS_BASE_URL", manifestServer.URL, t)

	// Unassigned settings outlive the test, so put them back.
	t.Cleanup(func() {
		require.NoError(t, s.DS.SetPatchDeadlineSettings(context.Background(), *fleet.DefaultPatchDeadlineSettings(0)))
	})

	dir := t.TempDir()
	globalFile := filepath.Join(dir, "global.yml")
	require.NoError(t, os.WriteFile(globalFile, []byte(`
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`), 0o644))

	softwareTeam, plainTeam := "rt_software_"+uuid.NewString(), "rt_plain_"+uuid.NewString()
	softwareFile := filepath.Join(dir, "software.yml")
	require.NoError(t, os.WriteFile(softwareFile, fmt.Appendf(nil, `
controls:
software:
  fleet_maintained_apps:
    - slug: %[1]s
  patch_deadline_settings:
    days: [monday, thursday]
    time: "09:30"
policies:
  - name: deadline-policy
    type: patch
    fleet_maintained_app_slug: %[1]s
    patch_deadline: true
agent_options:
name: %[2]s
settings:
  secrets: [{"secret":"software_secret"}]
reports:
`, slug, softwareTeam), 0o644))
	plainFile := filepath.Join(dir, "plain.yml")
	require.NoError(t, os.WriteFile(plainFile, fmt.Appendf(nil, `
controls:
software:
  patch_deadline_settings:
    days: [wednesday]
    time: "08:15"
policies:
reports:
agent_options:
name: %s
settings:
  secrets: [{"secret":"plain_secret"}]
`, plainTeam), 0o644))
	unassignedFile := filepath.Join(dir, "unassigned.yml")
	require.NoError(t, os.WriteFile(unassignedFile, []byte(`name: Unassigned
controls:
policies:
software:
  patch_deadline_settings:
    days: [friday]
    time: "11:45"
`), 0o644))

	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", softwareFile, "-f", plainFile, "-f", unassignedFile,
	}))
	require.Equal(t, 3, takeEdited())

	type settings struct {
		days []string
		time string
	}
	want := map[string]settings{
		softwareTeam: {[]string{"monday", "thursday"}, "09:30"},
		plainTeam:    {[]string{"wednesday"}, "08:15"},
		"Unassigned": {[]string{"friday"}, "11:45"},
	}
	assertStored := func() {
		for name, w := range want {
			var fleetID uint
			if name != "Unassigned" {
				tm, err := s.DS.TeamByName(ctx, name)
				require.NoError(t, err)
				fleetID = tm.ID
			}
			got, err := s.DS.GetPatchDeadlineSettings(ctx, fleetID)
			require.NoError(t, err)
			require.Equal(t, w.days, got.Days, name)
			require.Equal(t, w.time, got.Time, name)
		}
	}
	assertStored()
	softwareTeamRow, err := s.DS.TeamByName(ctx, softwareTeam)
	require.NoError(t, err)

	admin := fleet.User{
		Name:       "Admin " + uuid.NewString(),
		Email:      uuid.NewString() + "@example.com",
		GlobalRole: new(fleet.RoleAdmin),
	}
	require.NoError(t, admin.SetPassword(test.GoodPassword, 10, 10))
	_, err = s.DS.NewUser(ctx, &admin)
	require.NoError(t, err)
	adminConfig := s.createFleetctlConfig(t, admin)

	genDir := t.TempDir()
	_, err = fleetctltest.RunAppNoChecks([]string{"generate-gitops", "--config", adminConfig.Name(), "--dir", genDir, "--insecure"})
	require.NoError(t, err)

	genFleetFiles, err := filepath.Glob(filepath.Join(genDir, "fleets", "*.yml"))
	require.NoError(t, err)
	require.Len(t, genFleetFiles, 3)
	genFiles := []string{filepath.Join(genDir, "default.yml")}
	for _, f := range genFleetFiles {
		b, err := os.ReadFile(f) //nolint:gosec // reading generated files under t.TempDir()
		require.NoError(t, err)
		var gen map[string]any
		require.NoError(t, yaml.Unmarshal(b, &gen))
		name, ok := gen["name"].(string)
		require.True(t, ok, f)
		w, ok := want[name]
		require.True(t, ok, "unexpected fleet %q", name)

		sw, ok := gen["software"].(map[string]any)
		require.True(t, ok, "software for %s", name)
		got, ok := sw["patch_deadline_settings"].(map[string]any)
		require.True(t, ok, "patch_deadline_settings for %s", name)
		require.Equal(t, w.time, got["time"], name)
		require.ElementsMatch(t, w.days, got["days"], name)
		require.NotContains(t, got, "fleet_id", name)
		if name == plainTeam {
			require.Len(t, sw, 1, "a fleet without software holds only the settings")
		}
		if name == softwareTeam {
			pols, ok := gen["policies"].([]any)
			require.True(t, ok)
			require.Len(t, pols, 1)
			pol, ok := pols[0].(map[string]any)
			require.True(t, ok)
			require.Equal(t, true, pol["patch_deadline"])
		}
		genFiles = append(genFiles, f)
	}

	// The generated files apply as they are: no quotes error, no change, no activity.
	args := []string{"gitops", "--config", fleetctlConfig.Name()}
	for _, f := range genFiles {
		args = append(args, "-f", f)
	}
	out := fleetctltest.RunAppForTest(t, args)
	s.assertRealRunOutput(t, out)
	require.NotContains(t, out, "patch deadline settings")
	require.Zero(t, takeEdited())
	assertStored()

	pols, err := s.DS.ListMergedTeamPolicies(ctx, softwareTeamRow.ID, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, pols, 1)
	require.True(t, pols[0].PatchDeadline)
}

// TestGenerateGitopsExceptionsRoundTrip applies generate-gitops output with labels, secrets and software excepted, and
// checks that what the Fleet UI manages survives the run.
func (s *enterpriseIntegrationGitopsTestSuite) TestGenerateGitopsExceptionsRoundTrip() {
	t := s.T()
	ctx := t.Context()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)
	t.Setenv("FLEET_URL", s.Server.URL)

	slug, installer := s.setupDarwinFMA(t)
	manifestServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+slug+".json" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(ma.FMAManifestFile{
			Versions: []*ma.FMAManifestApp{{
				Version:            "1.0",
				Queries:            ma.FMAQueries{Exists: "SELECT 1 FROM osquery_info;"},
				InstallerURL:       installer + "/foo.pkg",
				InstallScriptRef:   "fooscript",
				UninstallScriptRef: "fooscript",
				SHA256:             "no_check", // See ma.noCheckHash
			}},
			Refs: map[string]string{"fooscript": "echo hello"},
		})
	}))
	t.Cleanup(manifestServer.Close)
	dev_mode.SetOverride("FLEET_DEV_MAINTAINED_APPS_BASE_URL", manifestServer.URL, t)

	teamName := "exceptions_" + uuid.NewString()
	team, err := s.DS.NewTeam(ctx, &fleet.Team{Name: teamName})
	require.NoError(t, err)
	assetsByBearer := map[string][]vpp.Asset{}
	testing_utils.StartAndServeVPPServerWithAssets(t, assetsByBearer)
	tokenData, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Acme", "Acme US")
	require.NoError(t, err)
	tok, err := s.DS.InsertVPPToken(ctx, tokenData)
	require.NoError(t, err)
	_, err = s.DS.UpdateVPPTokenTeams(ctx, tok.ID, []uint{team.ID})
	require.NoError(t, err)
	tok, err = s.DS.GetVPPToken(ctx, tok.ID)
	require.NoError(t, err)
	assetsByBearer[tok.Token] = []vpp.Asset{{AdamID: "1", PricingParam: "STDQ", AvailableCount: 5}}

	dir := t.TempDir()
	profilePath := filepath.Join(dir, "exceptions.mobileconfig")
	require.NoError(t, os.WriteFile(profilePath, []byte(test.GenerateMDMAppleProfile("exceptions-profile", "com.example.exceptions", uuid.NewString())), 0o644))
	globalFile := filepath.Join(dir, "global.yml")
	require.NoError(t, os.WriteFile(globalFile, fmt.Appendf(nil, `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets: [{"secret":"exceptions_global_secret"}]
  mdm:
    volume_purchasing_program:
      - location: Acme US
        fleets:
          - %s
labels:
  - name: exceptions-global-label
    label_membership_type: dynamic
    query: SELECT 1
policies:
reports:
`, teamName), 0o644))
	teamFile := filepath.Join(dir, "team.yml")
	require.NoError(t, os.WriteFile(teamFile, fmt.Appendf(nil, `
name: %[2]s
settings:
  secrets: [{"secret":"exceptions_fleet_secret"}]
labels:
  - name: exceptions-fleet-label
    label_membership_type: dynamic
    query: SELECT 2
software:
  fleet_maintained_apps:
    - slug: %[1]s
  app_store_apps:
    - app_store_id: "1"
policies:
  - name: exceptions-patch-policy
    type: patch
    fleet_maintained_app_slug: %[1]s
  - name: exceptions-install-policy
    query: SELECT 1;
    platform: darwin
    install_software:
      fleet_maintained_app_slug: %[1]s
  - name: exceptions-label-policy
    query: SELECT 1;
    labels_include_any:
      - exceptions-global-label
      - exceptions-fleet-label
  - name: exceptions-vpp-policy
    query: SELECT 1;
    platform: darwin
    install_software:
      app_store_id: "1"
controls:
  apple_settings:
    configuration_profiles:
      - path: %[3]s
        labels_include_any:
          - exceptions-global-label
          - exceptions-fleet-label
agent_options:
reports:
`, slug, teamName, profilePath), 0o644))
	unassignedFile := filepath.Join(dir, "unassigned.yml")
	require.NoError(t, os.WriteFile(unassignedFile, []byte(`name: Unassigned
controls:
policies:
software:
`), 0o644))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", teamFile, "-f", unassignedFile,
	}))

	appConf, err := s.DS.AppConfig(ctx)
	require.NoError(t, err)
	appConf.GitOpsConfig.Exceptions = fleet.GitOpsExceptions{Labels: true, Secrets: true, Software: true}
	require.NoError(t, s.DS.SaveAppConfig(ctx, appConf))
	t.Cleanup(func() {
		// t.Context() is already canceled when cleanups run.
		cfg, err := s.DS.AppConfig(context.Background())
		require.NoError(t, err)
		cfg.GitOpsConfig.Exceptions = fleet.GitOpsExceptions{}
		require.NoError(t, s.DS.SaveAppConfig(context.Background(), cfg))
	})

	admin := fleet.User{
		Name:       "Admin " + uuid.NewString(),
		Email:      uuid.NewString() + "@example.com",
		GlobalRole: new(fleet.RoleAdmin),
	}
	require.NoError(t, admin.SetPassword(test.GoodPassword, 10, 10))
	_, err = s.DS.NewUser(ctx, &admin)
	require.NoError(t, err)
	adminConfig := s.createFleetctlConfig(t, admin)

	genDir := t.TempDir()
	out, err := fleetctltest.RunAppNoChecks([]string{"generate-gitops", "--config", adminConfig.Name(), "--dir", genDir, "--insecure"})
	require.NoError(t, err)
	for _, key := range []string{"labels", "secrets", "software"} {
		require.Contains(t, out.String(), fmt.Sprintf("%q is excepted from GitOps management and was left out", key))
	}

	genFiles := []string{filepath.Join(genDir, "default.yml")}
	fleetFiles, err := filepath.Glob(filepath.Join(genDir, "fleets", "*.yml"))
	require.NoError(t, err)
	require.Len(t, fleetFiles, 2)
	genFiles = append(genFiles, fleetFiles...)
	for _, f := range genFiles {
		b, err := os.ReadFile(f) //nolint:gosec // reading generated files under t.TempDir()
		require.NoError(t, err)
		var gen map[string]any
		require.NoError(t, yaml.Unmarshal(b, &gen))
		require.NotContains(t, gen, "labels", f)
		require.NotContains(t, gen, "software", f)
		for _, settingsKey := range []string{"org_settings", "settings"} {
			if settings, ok := gen[settingsKey].(map[string]any); ok {
				require.NotContains(t, settings, "secrets", f)
			}
		}
	}

	args := []string{"gitops", "--config", fleetctlConfig.Name()}
	for _, f := range genFiles {
		args = append(args, "-f", f)
	}
	fleetctltest.RunAppForTest(t, append(args, "--dry-run"))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, args))

	require.Equal(t, map[string]uint{"exceptions-global-label": 0, "exceptions-fleet-label": team.ID}, labelTeamIDResult(t, s, ctx))
	for teamID, secret := range map[uint]string{0: "exceptions_global_secret", team.ID: "exceptions_fleet_secret"} {
		var id *uint
		if teamID != 0 {
			id = &teamID
		}
		secrets, err := s.DS.GetEnrollSecrets(ctx, id)
		require.NoError(t, err)
		require.Len(t, secrets, 1)
		require.Equal(t, secret, secrets[0].Secret)
	}
	titles, _, _, err := s.DS.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{AvailableForInstall: true, TeamID: &team.ID},
		fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)
	require.Len(t, titles, 2)
	pols, err := s.DS.ListMergedTeamPolicies(ctx, team.ID, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, pols, 4)
	for _, p := range pols {
		switch p.Name {
		case "exceptions-patch-policy":
			require.NotNil(t, p.PatchSoftwareTitleID)
		case "exceptions-install-policy":
			require.NotNil(t, p.SoftwareInstallerID)
		case "exceptions-label-policy":
			require.Len(t, p.LabelsIncludeAny, 2)
		case "exceptions-vpp-policy":
			require.NotNil(t, p.VPPAppsTeamsID)
		}
	}
	profs, _, err := s.DS.ListMDMConfigProfiles(ctx, &team.ID, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, profs, 1)
	require.Len(t, profs[0].LabelsIncludeAny, 2)
}

func (s *enterpriseIntegrationGitopsTestSuite) TestGitOpsRemovedFMAEmitsPolicyDeletedActivities() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)
	t.Setenv("FLEET_URL", s.Server.URL)

	sharedSlug, sharedInstaller := s.setupDarwinFMA(t)
	patchAndInstallSlug, patchAndInstallInstaller := s.setupDarwinFMA(t)
	teamName := uuid.NewString()

	manifestFor := func(installerURL string) ma.FMAManifestFile {
		return ma.FMAManifestFile{
			Versions: []*ma.FMAManifestApp{{
				Version:            "1.0",
				Queries:            ma.FMAQueries{Exists: "SELECT 1 FROM osquery_info;"},
				InstallerURL:       installerURL + "/foo.pkg",
				InstallScriptRef:   "fooscript",
				UninstallScriptRef: "fooscript",
				SHA256:             "no_check", // See ma.noCheckHash
			}},
			Refs: map[string]string{"fooscript": "echo hello"},
		}
	}
	manifestServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var installerURL string
		switch r.URL.Path {
		case "/" + sharedSlug + ".json":
			installerURL = sharedInstaller
		case "/" + patchAndInstallSlug + ".json":
			installerURL = patchAndInstallInstaller
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(manifestFor(installerURL))
	}))
	t.Cleanup(manifestServer.Close)
	dev_mode.SetOverride("FLEET_DEV_MAINTAINED_APPS_BASE_URL", manifestServer.URL, t)

	const globalConfig = `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`
	teamWithFMAAndPolicies := fmt.Sprintf(`
controls:
software:
  fleet_maintained_apps:
    - slug: %s
    - slug: %s
policies:
  - name: install-policy
    query: SELECT 1
    install_software:
      fleet_maintained_app_slug: %s
  - name: patch-policy
    type: patch
    fleet_maintained_app_slug: %s
  - name: patch-and-install-policy
    type: patch
    fleet_maintained_app_slug: %s
    install_software:
      fleet_maintained_app_slug: %s
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
reports:
`, sharedSlug, patchAndInstallSlug, sharedSlug, sharedSlug, patchAndInstallSlug, patchAndInstallSlug, teamName)
	teamEmpty := fmt.Sprintf(`
controls:
software:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
reports:
`, teamName)

	globalFile := filepath.Join(t.TempDir(), "global.yml")
	require.NoError(t, os.WriteFile(globalFile, []byte(globalConfig), 0o644))
	teamFile := filepath.Join(t.TempDir(), "team.yml")

	require.NoError(t, os.WriteFile(teamFile, []byte(teamWithFMAAndPolicies), 0o644))
	s.assertRealRunOutputWithDeprecation(t, fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", teamFile,
	}), true)

	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)
	pols, err := s.DS.ListMergedTeamPolicies(ctx, team.ID, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, pols, 3)
	policyIDsByName := map[string]uint{}
	for _, p := range pols {
		policyIDsByName[p.Name] = p.ID
	}
	require.Contains(t, policyIDsByName, "install-policy")
	require.Contains(t, policyIDsByName, "patch-policy")
	require.Contains(t, policyIDsByName, "patch-and-install-policy")

	flush := s.captureDeletedPolicyActivities(t)
	require.NoError(t, os.WriteFile(teamFile, []byte(teamEmpty), 0o644))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", teamFile,
	}))

	pols, err = s.DS.ListMergedTeamPolicies(ctx, team.ID, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Empty(t, pols, "all policies should be removed after FMA installer is removed")

	deletedIDs := map[uint]bool{}
	for _, d := range flush() {
		deletedIDs[d.ID] = true
	}
	for _, name := range []string{"install-policy", "patch-policy", "patch-and-install-policy"} {
		require.True(t, deletedIDs[policyIDsByName[name]],
			"expected deleted_policy activity for %q (id=%d), got activities for IDs %v",
			name, policyIDsByName[name], deletedIDs)
	}
}

// TestGitOpsFleetMaintainedAppFileReferences applies Fleet-maintained apps through
// path and paths references and asserts the applied state matches what an inline
// declaration produces, and that duplicate declarations of the same app are rejected.
func (s *enterpriseIntegrationGitopsTestSuite) TestGitOpsFleetMaintainedAppFileReferences() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)
	t.Setenv("FLEET_URL", s.Server.URL)

	slugA, installerA := s.setupDarwinFMA(t)
	slugB, installerB := s.setupDarwinFMA(t)
	teamName := uuid.NewString()

	installerBySlug := map[string]string{slugA: installerA, slugB: installerB}
	manifestServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for slug, installer := range installerBySlug {
			if r.URL.Path != "/"+slug+".json" {
				continue
			}
			_ = json.NewEncoder(w).Encode(ma.FMAManifestFile{
				Versions: []*ma.FMAManifestApp{{
					Version:            "1.0",
					Queries:            ma.FMAQueries{Exists: "SELECT 1 FROM osquery_info;"},
					InstallerURL:       installer + "/foo.pkg",
					InstallScriptRef:   "fooscript",
					UninstallScriptRef: "fooscript",
					SHA256:             "no_check",
				}},
				Refs: map[string]string{"fooscript": "echo hello"},
			})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(manifestServer.Close)
	dev_mode.SetOverride("FLEET_DEV_MAINTAINED_APPS_BASE_URL", manifestServer.URL, t)

	const globalConfig = `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`
	baseDir := t.TempDir()
	globalFile := filepath.Join(baseDir, "global.yml")
	require.NoError(t, os.WriteFile(globalFile, []byte(globalConfig), 0o644))

	libDir := filepath.Join(baseDir, "lib")
	require.NoError(t, os.MkdirAll(libDir, 0o755))
	writeLib := func(name, body string) {
		require.NoError(t, os.WriteFile(filepath.Join(libDir, name), []byte(body), 0o644))
	}
	writeLib("a.yml", fmt.Sprintf("- slug: %s\n  self_service: true\n", slugA))
	writeLib("b.yml", fmt.Sprintf("- slug: %s\n", slugB))
	writeLib("dup1.yml", fmt.Sprintf("- slug: %s\n  self_service: true\n", slugA))
	writeLib("dup2.yml", fmt.Sprintf("- slug: %s\n  self_service: false\n", slugA))

	teamFile := filepath.Join(baseDir, "team.yml")
	writeTeamFile := func(softwareBody string) {
		cfg := fmt.Sprintf(`
controls:
software:
  fleet_maintained_apps:
%s
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
reports:
`, softwareBody, teamName)
		require.NoError(t, os.WriteFile(teamFile, []byte(cfg), 0o644))
	}
	apply := func(softwareBody string) {
		writeTeamFile(softwareBody)
		s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{
			"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", teamFile,
		}))
	}
	applyWithError := func(softwareBody string) error {
		writeTeamFile(softwareBody)
		_, err := fleetctltest.RunAppNoChecks([]string{
			"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", teamFile,
		})
		return err
	}

	type applied struct {
		Slug        string `db:"slug"`
		SelfService bool   `db:"self_service"`
	}
	installers := func(teamID uint) []applied {
		var out []applied
		mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &out, `
				SELECT fma.slug, si.self_service
				FROM software_installers si
				JOIN fleet_maintained_apps fma ON fma.id = si.fleet_maintained_app_id
				WHERE si.global_or_team_id = ?
				ORDER BY fma.slug`, teamID)
		})
		return out
	}

	// A single path reference applies the app, carrying the referenced file's fields.
	apply("    - path: lib/a.yml")
	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)
	require.Equal(t, []applied{{Slug: slugA, SelfService: true}}, installers(team.ID))

	// A paths glob applies every app across every matched file.
	apply(`    - paths: "lib/[ab].yml"`)
	got := installers(team.ID)
	require.Len(t, got, 2)
	require.ElementsMatch(t, []applied{{Slug: slugA, SelfService: true}, {Slug: slugB}}, got)

	// The same app declared in two referenced files is rejected, matching what two
	// inline declarations produce, and the previously applied state is left untouched.
	want := installers(team.ID)
	err = applyWithError("    - path: lib/dup1.yml\n    - path: lib/dup2.yml")
	require.ErrorContains(t, err, "duplicate fleet_maintained_apps slugs: ["+slugA+"]")
	require.ElementsMatch(t, want, installers(team.ID))

	err = applyWithError(fmt.Sprintf("    - slug: %s\n      self_service: true\n    - slug: %s\n      self_service: false", slugA, slugA))
	require.ErrorContains(t, err, "duplicate fleet_maintained_apps slugs: ["+slugA+"]")
	require.ElementsMatch(t, want, installers(team.ID))
}

// TestGitOpsAppStoreAppFileReferences is the App Store counterpart to
// TestGitOpsFleetMaintainedAppFileReferences. Adam IDs 1 and 2 are the assets
// StartAndServeVPPServer licenses.
func (s *enterpriseIntegrationGitopsTestSuite) TestGitOpsAppStoreAppFileReferences() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)
	t.Setenv("FLEET_URL", s.Server.URL)

	test.CreateInsertGlobalVPPToken(t, s.DS)
	testing_utils.StartAndServeVPPServer(t)
	teamName := uuid.NewString()

	globalConfig := fmt.Sprintf(`
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
  mdm:
    volume_purchasing_program:
      - location: Jungle
        fleets:
          - %s
policies:
reports:
`, teamName)

	baseDir := t.TempDir()
	globalFile := filepath.Join(baseDir, "global.yml")
	require.NoError(t, os.WriteFile(globalFile, []byte(globalConfig), 0o644))

	libDir := filepath.Join(baseDir, "lib")
	require.NoError(t, os.MkdirAll(libDir, 0o755))
	writeLib := func(name, body string) {
		require.NoError(t, os.WriteFile(filepath.Join(libDir, name), []byte(body), 0o644))
	}
	writeLib("a.yml", "- app_store_id: \"1\"\n  platform: darwin\n  self_service: true\n")
	writeLib("b.yml", "- app_store_id: \"2\"\n  platform: ios\n")
	writeLib("dup1.yml", "- app_store_id: \"1\"\n  platform: darwin\n  self_service: true\n")
	writeLib("dup2.yml", "- app_store_id: \"1\"\n  platform: darwin\n  self_service: false\n")

	teamFile := filepath.Join(baseDir, "team.yml")
	writeTeamFile := func(softwareBody string) {
		cfg := fmt.Sprintf(`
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
`, softwareBody, teamName)
		require.NoError(t, os.WriteFile(teamFile, []byte(cfg), 0o644))
	}
	apply := func(softwareBody string) {
		writeTeamFile(softwareBody)
		// assertRealRunOutput rejects the re-apply line the VPP flow emits.
		require.Contains(t, fleetctltest.RunAppForTest(t, []string{
			"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", teamFile,
		}), "gitops succeeded")
	}
	applyWithError := func(softwareBody string) error {
		writeTeamFile(softwareBody)
		_, err := fleetctltest.RunAppNoChecks([]string{
			"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", teamFile,
		})
		return err
	}

	type applied struct {
		AdamID      string `db:"adam_id"`
		Platform    string `db:"platform"`
		SelfService bool   `db:"self_service"`
	}
	assigned := func(teamID uint) []applied {
		var out []applied
		mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &out,
				`SELECT adam_id, platform, self_service FROM vpp_apps_teams
				 WHERE global_or_team_id = ? ORDER BY adam_id, platform`, teamID)
		})
		return out
	}

	apply(`    - path: lib/a.yml`)
	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)
	require.Equal(t, []applied{{AdamID: "1", Platform: "darwin", SelfService: true}}, assigned(team.ID))

	apply(`    - paths: "lib/[ab].yml"`)
	require.ElementsMatch(t, []applied{
		{AdamID: "1", Platform: "darwin", SelfService: true},
		{AdamID: "2", Platform: "ios"},
	}, assigned(team.ID))

	// Duplicates through references must land the same way as duplicates declared
	// inline. Each run starts from empty so the comparison isn't reading stale state.
	apply("")
	require.Empty(t, assigned(team.ID))
	err = applyWithError("    - path: lib/dup1.yml\n    - path: lib/dup2.yml")
	require.ErrorContains(t, err, `More than one version is named "Default version"`)
	require.Empty(t, assigned(team.ID))

	err = applyWithError("    - app_store_id: \"1\"\n      platform: darwin\n      self_service: true\n    - app_store_id: \"1\"\n      platform: darwin\n      self_service: false")
	require.ErrorContains(t, err, `More than one version is named "Default version"`)
	require.Empty(t, assigned(team.ID))
}

// TestGitOpsVPPAppAutoUpdate tests that auto-update settings for VPP apps (iOS/iPadOS)
// are properly applied via GitOps.
func (s *enterpriseIntegrationGitopsTestSuite) TestGitOpsVPPAppAutoUpdate() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	// Create a global VPP token (location is "Jungle")
	test.CreateInsertGlobalVPPToken(t, s.DS)

	// Generate team name upfront since we need it in the global template
	teamName := uuid.NewString()

	// The global template includes VPP token assignment to the team
	// The location "Jungle" comes from test.CreateInsertGlobalVPPToken
	globalTemplate := fmt.Sprintf(`
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
  mdm:
    volume_purchasing_program:
      - location: Jungle
        fleets:
          - %s
policies:
reports:
`, teamName)

	teamTemplate := `
controls:
software:
  app_store_apps:
    - app_store_id: "2"
      platform: ios
      self_service: false
      auto_update_enabled: true
      auto_update_window_start: "02:00"
      auto_update_window_end: "06:00"
    - app_store_id: "2"
      platform: ipados
      self_service: false
      auto_update_enabled: true
      auto_update_window_start: "03:00"
      auto_update_window_end: "07:00"
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
`

	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(globalTemplate)
	require.NoError(t, err)
	err = globalFile.Close()
	require.NoError(t, err)
	teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = teamFile.WriteString(fmt.Sprintf(teamTemplate, teamName))
	require.NoError(t, err)
	err = teamFile.Close()
	require.NoError(t, err)

	t.Setenv("FLEET_URL", s.Server.URL)

	testing_utils.StartAndServeVPPServer(t)

	dryRunOutput := fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFile.Name(), "--dry-run"})
	require.Contains(t, dryRunOutput, "gitops dry run succeeded")

	realRunOutput := fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFile.Name()})
	require.Contains(t, realRunOutput, "gitops succeeded")

	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)

	// Verify VPP apps were added
	titles, _, _, err := s.DS.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{AvailableForInstall: true, TeamID: &team.ID},
		fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)
	require.Len(t, titles, 2) // One for iOS, one for iPadOS

	// Verify auto-update schedules were created in the database
	type autoUpdateSchedule struct {
		TitleID   uint   `db:"title_id"`
		TeamID    uint   `db:"team_id"`
		Enabled   bool   `db:"enabled"`
		StartTime string `db:"start_time"`
		EndTime   string `db:"end_time"`
	}
	var schedules []autoUpdateSchedule
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &schedules,
			`SELECT va.title_id, vat.global_or_team_id AS team_id, vat.update_schedule_enabled AS enabled, vat.start_time, vat.end_time
			FROM vpp_apps_teams vat
			JOIN vpp_apps va ON va.adam_id = vat.adam_id AND va.platform = vat.platform
			WHERE vat.global_or_team_id = ?
			ORDER BY va.title_id`, team.ID)
	})

	require.Len(t, schedules, 2)

	for _, schedule := range schedules {
		require.Equal(t, team.ID, schedule.TeamID)
		require.True(t, schedule.Enabled)

		var foundTitle *fleet.SoftwareTitleListResult
		for i := range titles {
			if titles[i].ID == schedule.TitleID {
				foundTitle = &titles[i]
				break
			}
		}
		require.NotNil(t, foundTitle, "should find title for schedule")

		// Verify the correct start/end times based on source
		switch foundTitle.Source {
		case "ios_apps":
			require.Equal(t, "02:00", schedule.StartTime)
			require.Equal(t, "06:00", schedule.EndTime)
		case "ipados_apps":
			require.Equal(t, "03:00", schedule.StartTime)
			require.Equal(t, "07:00", schedule.EndTime)
		default:
			t.Fatalf("unexpected source: %s", foundTitle.Source)
		}
	}

	// Now apply a config without auto-update fields for the iPadOS app and verify they're cleared
	teamTemplateNoAutoUpdate := `
controls:
software:
  app_store_apps:
    - app_store_id: "2"
      platform: ios
      self_service: false
      auto_update_enabled: true
      auto_update_window_start: "02:00"
      auto_update_window_end: "06:00"
    - app_store_id: "2"
      platform: ipados
      self_service: false
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
`

	teamFileNoAutoUpdate, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = teamFileNoAutoUpdate.WriteString(fmt.Sprintf(teamTemplateNoAutoUpdate, teamName))
	require.NoError(t, err)
	err = teamFileNoAutoUpdate.Close()
	require.NoError(t, err)

	// Apply the updated config
	realRunOutput = fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFileNoAutoUpdate.Name()})
	require.Contains(t, realRunOutput, "gitops succeeded")

	// Verify auto-update schedules: iOS should still have settings, iPadOS should be disabled
	var updatedSchedules []autoUpdateSchedule
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &updatedSchedules,
			`SELECT va.title_id, vat.global_or_team_id AS team_id, vat.update_schedule_enabled AS enabled, vat.start_time, vat.end_time
			FROM vpp_apps_teams vat
			JOIN vpp_apps va ON va.adam_id = vat.adam_id AND va.platform = vat.platform
			WHERE vat.global_or_team_id = ?
			ORDER BY va.title_id`, team.ID)
	})

	require.Len(t, updatedSchedules, 2)

	for _, schedule := range updatedSchedules {
		var foundTitle *fleet.SoftwareTitleListResult
		for i := range titles {
			if titles[i].ID == schedule.TitleID {
				foundTitle = &titles[i]
				break
			}
		}
		require.NotNil(t, foundTitle, "should find title for schedule")

		switch foundTitle.Source {
		case "ios_apps":
			// iOS app should still have auto-update enabled
			require.True(t, schedule.Enabled)
			require.Equal(t, "02:00", schedule.StartTime)
			require.Equal(t, "06:00", schedule.EndTime)
		case "ipados_apps":
			// iPadOS app should now have auto-update disabled (fields removed from config)
			// but the previous start/end times should still be preserved in the database
			require.False(t, schedule.Enabled)
			require.Equal(t, "03:00", schedule.StartTime)
			require.Equal(t, "07:00", schedule.EndTime)
		default:
			t.Fatalf("unexpected source: %s", foundTitle.Source)
		}
	}
}

// TestFleetDesktopSettingsBrowserAlternativeHost tests that user can mutate the fleet_desktop.alternative_browser_host
// setting via GitOps.
func (s *enterpriseIntegrationGitopsTestSuite) TestFleetDesktopSettingsBrowserAlternativeHost() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetCfg := s.createFleetctlConfig(t, user)

	type tmplParams struct {
		AlternativeBrowserHost string
	}
	globalCfgTpl, err := template.New("t1").Parse(`
agent_options:
controls:
reports:
policies:
org_settings:
  secrets:
    - secret: test_secret
  fleet_desktop:
    {{ .AlternativeBrowserHost }}
`)
	require.NoError(t, err)

	// Set the required environment variables
	t.Setenv("FLEET_URL", s.Server.URL)
	t.Setenv("FLEET_GLOBAL_ENROLL_SECRET", "global_enroll_secret")
	t.Setenv("FLEET_WORKSTATIONS_ENROLL_SECRET", "workstations_enroll_secret")
	t.Setenv("FLEET_WORKSTATIONS_CANARY_ENROLL_SECRET", "workstations_canary_enroll_secret")

	testCases := []struct {
		Name                   string
		AlternativeBrowserHost string
		Expected               string
		ShouldError            bool
	}{
		{
			Name:                   "custom",
			AlternativeBrowserHost: `alternative_browser_host: "example1.com"`,
			Expected:               "example1.com",
		},
		{
			Name:                   "empty value",
			AlternativeBrowserHost: `alternative_browser_host: ""`,
			Expected:               "",
		},
		{
			Name:                   "invalid value",
			AlternativeBrowserHost: `alternative_browser_host: "http://example2.com"`,
			ShouldError:            true,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.Name, func(t *testing.T) {
			globalCfgFile, err := os.CreateTemp(t.TempDir(), "*.yml")
			require.NoError(t, err)

			require.NoError(t, globalCfgTpl.Execute(globalCfgFile, tmplParams{
				AlternativeBrowserHost: testCase.AlternativeBrowserHost,
			}))

			if testCase.ShouldError {
				fleetctltest.RunAppCheckErr(t, []string{"gitops", "--config", fleetCfg.Name(), "-f", globalCfgFile.Name()}, "applying fleet config: PATCH /api/latest/fleet/config received status 422 Validation Failed: must be a valid hostname or IP address")
			} else {
				s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetCfg.Name(), "-f", globalCfgFile.Name(), "--dry-run"}))
				s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetCfg.Name(), "-f", globalCfgFile.Name()}))
			}

			storedCfg, err := s.DS.AppConfig(ctx)
			require.NoError(t, err)
			require.NotNil(t, storedCfg)
			require.Equal(t, testCase.Expected, storedCfg.FleetDesktop.AlternativeBrowserHost)
		})
	}
}

func (s *enterpriseIntegrationGitopsTestSuite) TestFleetDesktopSettingsSSOEnabled() {
	t := s.T()
	ctx := t.Context()

	user := s.createGitOpsUser(t)
	fleetCfg := s.createFleetctlConfig(t, user)

	globalCfgTpl, err := template.New("t1").Parse(`
agent_options:
controls:
reports:
policies:
org_settings:
  secrets:
    - secret: test_secret
{{ if .IdP }}  mdm:
    end_user_authentication:
      idp_name: Okta
      entity_id: fleet
      metadata_url: https://idp.example.com/metadata
{{ end }}{{ if .FleetDesktop }}  fleet_desktop:
    sso_enabled: {{ .SSOEnabled }}
{{ end }}`)
	require.NoError(t, err)

	t.Setenv("FLEET_URL", s.Server.URL)
	t.Setenv("FLEET_GLOBAL_ENROLL_SECRET", "global_enroll_secret")

	writeCfg := func(t *testing.T, ssoEnabled, idp bool) string {
		t.Helper()
		return writeCfgOpts(t, globalCfgTpl, ssoEnabled, idp, true)
	}

	// captured activities are drained on every read
	getActivities := s.captureSSOFleetDesktopActivities(t)

	assertStored := func(t *testing.T, wantSSO, wantIdP bool) {
		t.Helper()
		storedCfg, err := s.DS.AppConfig(ctx)
		require.NoError(t, err)
		require.Equal(t, wantSSO, storedCfg.FleetDesktop.SSOEnabled)
		require.Equal(t, wantIdP, !storedCfg.MDM.EndUserAuthentication.IsEmpty())
	}

	// The dry run has to reject this: the prerequisite is checked before the
	// dry-run return, so a bad config fails in CI rather than on the real apply.
	// The non-dry-run 422 is covered by the enterprise API integration test.
	noIdPCfg := writeCfg(t, true, false)
	fleetctltest.RunAppCheckErr(t, []string{"gitops", "--config", fleetCfg.Name(), "-f", noIdPCfg, "--dry-run"},
		"applying fleet config: PATCH /api/latest/fleet/config received status 422 Validation Failed: Couldn't enable single sign-on for Fleet Desktop because no IdP is configured. Please configure it and try again.")
	assertStored(t, false, false)
	require.Empty(t, getActivities())

	// setting the IdP and the flag in the same run succeeds
	enabledCfg := writeCfg(t, true, true)
	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetCfg.Name(), "-f", enabledCfg, "--dry-run"}))
	require.Empty(t, getActivities(), "dry run must not emit activities")

	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetCfg.Name(), "-f", enabledCfg}))
	assertStored(t, true, true)
	require.Equal(t,
		[]string{fleet.ActivityTypeEnabledSSOFleetDesktop{}.ActivityName()},
		activityNames(getActivities()))

	// dropping the mdm block while SSO is on clears the IdP in overwrite mode,
	// which the reverse guard has to reject
	fleetctltest.RunAppCheckErr(t, []string{"gitops", "--config", fleetCfg.Name(), "-f", noIdPCfg},
		"applying fleet config: PATCH /api/latest/fleet/config received status 422 Validation Failed: Single sign-on for Fleet Desktop is enabled. Please disable it and try again.")
	assertStored(t, true, true)
	require.Empty(t, getActivities())

	// disabling emits the disabled activity
	disabledCfg := writeCfg(t, false, true)
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetCfg.Name(), "-f", disabledCfg}))
	assertStored(t, false, true)
	require.Equal(t,
		[]string{fleet.ActivityTypeDisabledSSOFleetDesktop{}.ActivityName()},
		activityNames(getActivities()))

	// GitOps is declarative: re-enable, then apply a config that keeps the IdP
	// but drops fleet_desktop entirely. The setting has to go back to false.
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetCfg.Name(), "-f", enabledCfg}))
	assertStored(t, true, true)
	require.Equal(t,
		[]string{fleet.ActivityTypeEnabledSSOFleetDesktop{}.ActivityName()},
		activityNames(getActivities()))

	omittedCfg := writeCfgOpts(t, globalCfgTpl, false, true, false)
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetCfg.Name(), "-f", omittedCfg}))
	assertStored(t, false, true)
	require.Equal(t,
		[]string{fleet.ActivityTypeDisabledSSOFleetDesktop{}.ActivityName()},
		activityNames(getActivities()))

	// Restore the shared suite's app config directly; another gitops run would
	// cost ~0.6s to assert nothing new.
	storedCfg, err := s.DS.AppConfig(ctx)
	require.NoError(t, err)
	storedCfg.MDM.EndUserAuthentication = fleet.MDMEndUserAuthentication{}
	require.NoError(t, s.DS.SaveAppConfig(ctx, storedCfg))
}

// writeCfgOpts renders the SSO gitops template. Pass fleetDesktop=false to leave
// the fleet_desktop block out of the file entirely.
func writeCfgOpts(t *testing.T, tpl *template.Template, ssoEnabled, idp, fleetDesktop bool) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	require.NoError(t, tpl.Execute(f, struct {
		SSOEnabled   bool
		IdP          bool
		FleetDesktop bool
	}{SSOEnabled: ssoEnabled, IdP: idp, FleetDesktop: fleetDesktop}))
	return f.Name()
}

func (s *enterpriseIntegrationGitopsTestSuite) captureSSOFleetDesktopActivities(t *testing.T) func() []activity_api.ActivityDetails {
	t.Helper()
	require.NotNil(t, s.activityMock, "activity mock should be wired up via TestServerOpts.ActivityMock")
	prev := s.activityMock.NewActivityFunc
	var (
		mu       sync.Mutex
		captured []activity_api.ActivityDetails
	)
	s.activityMock.NewActivityFunc = func(ctx context.Context, user *activity_api.User, a activity_api.ActivityDetails) error {
		switch a.(type) {
		case fleet.ActivityTypeEnabledSSOFleetDesktop, fleet.ActivityTypeDisabledSSOFleetDesktop:
			mu.Lock()
			captured = append(captured, a)
			mu.Unlock()
		}
		if prev != nil {
			return prev(ctx, user, a)
		}
		return nil
	}
	t.Cleanup(func() { s.activityMock.NewActivityFunc = prev })

	return func() []activity_api.ActivityDetails {
		mu.Lock()
		defer mu.Unlock()
		out := captured
		captured = nil
		return out
	}
}

func activityNames(acts []activity_api.ActivityDetails) []string {
	names := make([]string, 0, len(acts))
	for _, a := range acts {
		names = append(names, a.ActivityName())
	}
	return names
}

func (s *enterpriseIntegrationGitopsTestSuite) TestSpecialCaseTeamsVPPApps() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	// Create a global VPP token (location is "Jungle")
	test.CreateInsertGlobalVPPToken(t, s.DS)

	// Generate team name upfront since we need it in the global template
	teamName := uuid.NewString()

	// The global template includes VPP token assignment to the team
	// The location "Jungle" comes from test.CreateInsertGlobalVPPToken
	globalTemplate := `agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
  - secret: foobar
  mdm:
    volume_purchasing_program:
      - location: Jungle
        fleets:
          - %s
policies:
reports:
`

	teamTemplate := `
controls:
software:
  app_store_apps:
    - app_store_id: "2"
      platform: ios
      self_service: false
      auto_update_enabled: true
      auto_update_window_start: "02:00"
      auto_update_window_end: "06:00"
    - app_store_id: "2"
      platform: ipados
      self_service: false
      auto_update_enabled: true
      auto_update_window_start: "03:00"
      auto_update_window_end: "07:00"
reports:
policies:
agent_options:
name: %s
settings:
  %s
`

	testCases := []struct {
		specialCase  string
		teamName     string
		teamSettings string
	}{
		{
			specialCase:  "All fleets",
			teamName:     teamName,
			teamSettings: `secrets: [{"secret":"enroll_secret"}]`,
		},
		{
			specialCase: "Unassigned",
			teamName:    "Unassigned",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.specialCase, func(t *testing.T) {
			globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
			require.NoError(t, err)
			globalYAML := fmt.Sprintf(globalTemplate, tc.specialCase)
			_, err = globalFile.WriteString(globalYAML)
			require.NoError(t, err)
			err = globalFile.Close()
			require.NoError(t, err)
			teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
			require.NoError(t, err)
			_, err = fmt.Fprintf(teamFile, teamTemplate, tc.teamName, tc.teamSettings)
			require.NoError(t, err)
			err = teamFile.Close()
			require.NoError(t, err)

			teamFileName := teamFile.Name()

			if tc.specialCase == "Unassigned" {
				noTeamFilePath := filepath.Join(filepath.Dir(teamFile.Name()), "unassigned.yml")
				err = os.Rename(teamFile.Name(), noTeamFilePath)
				require.NoError(t, err)

				teamFileName = noTeamFilePath
			}

			t.Setenv("FLEET_URL", s.Server.URL)

			testing_utils.StartAndServeVPPServer(t)

			dryRunOutput := fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFileName, "--dry-run"})
			require.Contains(t, dryRunOutput, "gitops dry run succeeded")

			realRunOutput := fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFileName})
			require.Contains(t, realRunOutput, "gitops succeeded")

			var teamID uint
			if tc.specialCase != "Unassigned" {
				team, err := s.DS.TeamByName(ctx, teamName)
				require.NoError(t, err)
				teamID = team.ID
			}

			// Verify VPP apps were added
			titles, _, _, err := s.DS.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{AvailableForInstall: true, TeamID: &teamID},
				fleet.TeamFilter{User: test.UserAdmin})
			require.NoError(t, err)
			require.Len(t, titles, 2) // One for iOS, one for iPadOS
		})
	}
}

// default.yml assigns the Jungle token to a fleet that the same run creates. If that fleet fails to
// apply, the apps of the fleets that already exist must stay as they were.
func (s *enterpriseIntegrationGitopsTestSuite) TestVPPTokenMovesToNewFleet() {
	const (
		appleApp   = "software:\n  app_store_apps:\n    - app_store_id: \"2\"\n      platform: darwin\n"
		desertApp  = appleApp + "      location: Desert\n"
		windowsApp = "software:\n  app_store_apps:\n    - app_store_id: \"" + msChatGPTID + "\"\n      platform: windows\n"
		noApps     = "software:\n"

		setupApp      = "\n  setup_experience:\n    software:\n      - app_store_id: \"2\""
		addedPolicy   = "\n  - name: Added policy\n    query: SELECT 1;"
		installPolicy = "\n  - name: Install app\n    query: SELECT 1;\n    platform: darwin\n    install_software:\n      app_store_id: \"2\""
	)

	type assignments struct{ jungle, desert string }
	for _, tc := range []struct {
		name               string
		fleetName          string
		tokens, newTokens  assignments
		software           string // in the fleet's file before
		newSoftware        string // and in the run that creates New Fleet
		controls, policies string
		softwareExcepted   bool
		// The fleet's apps with their token, and whether a policy or the setup experience installs them.
		wantBefore, wantFailed, want []string
	}{
		{
			name: "fleet stays on the token", fleetName: "Fleet A",
			tokens: assignments{jungle: "Fleet A"}, newTokens: assignments{jungle: "Fleet A, New Fleet"},
			software: appleApp, newSoftware: appleApp, controls: setupApp, policies: installPolicy,
			wantBefore: []string{"Fleet A 2 Jungle policy setup"}, wantFailed: []string{"Fleet A 2 Jungle policy setup"}, want: []string{"Fleet A 2 Jungle policy setup"},
		},
		{
			name: "Unassigned stays on the token", fleetName: "Unassigned",
			tokens: assignments{jungle: "Unassigned"}, newTokens: assignments{jungle: "Unassigned, New Fleet"},
			software: appleApp, newSoftware: appleApp, policies: installPolicy,
			wantBefore: []string{"Unassigned 2 Jungle policy"}, wantFailed: []string{"Unassigned 2 Jungle policy"}, want: []string{"Unassigned 2 Jungle policy"},
		},
		{
			name: "app is on another token", fleetName: "Fleet A",
			tokens: assignments{jungle: "Fleet A", desert: "All fleets"}, newTokens: assignments{jungle: "New Fleet", desert: "All fleets"},
			software: desertApp, newSoftware: desertApp,
			wantBefore: []string{"Fleet A 2 Desert"}, wantFailed: []string{"Fleet A 2 Desert"}, want: []string{"Fleet A 2 Desert"},
		},
		{
			name: "another token covers All fleets", fleetName: "Fleet A",
			tokens: assignments{jungle: "Fleet A"}, newTokens: assignments{jungle: "New Fleet", desert: "All fleets"},
			software: appleApp, newSoftware: appleApp, policies: installPolicy,
			wantBefore: []string{"Fleet A 2 Jungle policy"}, wantFailed: []string{"Fleet A 2 Jungle policy"}, want: []string{"Fleet A 2 Desert policy"},
		},
		{
			name: "another token covers unassigned", fleetName: "Unassigned",
			tokens: assignments{jungle: "Unassigned"}, newTokens: assignments{jungle: "New Fleet", desert: "unassigned"},
			software: appleApp, newSoftware: appleApp,
			wantBefore: []string{"Unassigned 2 Jungle"}, wantFailed: []string{"Unassigned 2 Jungle"}, want: []string{"Unassigned 2 Desert"},
		},
		{
			name: "software excepted from GitOps", fleetName: "Fleet A",
			tokens: assignments{jungle: "Fleet A"}, newTokens: assignments{jungle: "New Fleet"},
			software: appleApp, softwareExcepted: true,
			wantBefore: []string{"Fleet A 2 Jungle"}, wantFailed: []string{"Fleet A 2 Jungle"},
		},
		{
			name: "Windows app needs no token", fleetName: "Fleet A",
			tokens: assignments{jungle: "Fleet A"}, newTokens: assignments{jungle: "New Fleet"},
			software: noApps, newSoftware: windowsApp,
			wantFailed: []string{"Fleet A " + msChatGPTID + " -"}, want: []string{"Fleet A " + msChatGPTID + " -"},
		},
	} {
		s.Run(tc.name, func() {
			t := s.T()
			defer s.TearDownTest()
			ctx := t.Context()
			startFakeMicrosoftStore(t)
			testing_utils.StartAndServeVPPServer(t)
			t.Setenv("FLEET_URL", s.Server.URL)
			cfg := s.createFleetctlConfig(t, s.createGitOpsUser(t)).Name()

			test.CreateInsertGlobalVPPToken(t, s.DS) // Jungle
			desert, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Diddy Kong", "Desert")
			require.NoError(t, err)
			_, err = s.DS.InsertVPPToken(ctx, desert)
			require.NoError(t, err)

			dir := t.TempDir()
			write := func(name, body string) string {
				path := filepath.Join(dir, name)
				require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
				return path
			}
			global := func(tokens assignments) string {
				return write("default.yml", fmt.Sprintf(`agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
  - secret: foobar
  mdm:
    volume_purchasing_program:
      - location: Jungle
        fleets: [%s]
      - location: Desert
        fleets: [%s]
policies:
reports:
`, tokens.jungle, tokens.desert))
			}
			fleetFile := func(policies, software string) string {
				if tc.fleetName == "Unassigned" {
					return write("unassigned.yml", fmt.Sprintf("name: Unassigned\ncontrols:%s\npolicies:%s\n%s", tc.controls, policies, software))
				}
				return write("fleet-a.yml", fmt.Sprintf(`name: %s
controls:%s
policies:%s
reports:
agent_options:
settings:
  secrets: [{"secret":"fleet-a"}]
%s`, tc.fleetName, tc.controls, policies, software))
			}
			newFleetFile := func(hostExpiryWindow int, software string) string {
				return write("new-fleet.yml", fmt.Sprintf(`name: New Fleet
controls:
policies:
reports:
agent_options:
settings:
  secrets: [{"secret":"new-fleet"}]
  host_expiry_settings:
    host_expiry_enabled: true
    host_expiry_window: %d
%s`, hostExpiryWindow, software))
			}
			run := func(files ...string) error {
				args := []string{"gitops", "--config", cfg}
				for _, f := range files {
					args = append(args, "-f", f)
				}
				_, err := fleetctltest.RunAppNoChecks(args)
				return err
			}
			requireApps := func(want []string) {
				t.Helper()
				var got []string
				mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
					return sqlx.SelectContext(ctx, q, &got, `
						SELECT CONCAT(COALESCE(t.name, 'Unassigned'), ' ', vat.adam_id, ' ', COALESCE(tok.location, '-'),
							IF(EXISTS (SELECT 1 FROM policies p WHERE p.vpp_apps_teams_id = vat.id), ' policy', ''),
							IF(vat.install_during_setup, ' setup', ''))
						FROM vpp_apps_teams vat
						LEFT JOIN teams t ON t.id = vat.team_id
						LEFT JOIN vpp_tokens tok ON tok.id = vat.vpp_token_id`)
				})
				require.ElementsMatch(t, want, got)
			}

			if tc.fleetName != "Unassigned" {
				_, err := s.DS.NewTeam(ctx, &fleet.Team{Name: tc.fleetName})
				require.NoError(t, err)
			}
			require.NoError(t, run(global(tc.tokens), fleetFile(tc.policies, tc.software)))
			requireApps(tc.wantBefore)

			newFleetSoftware := noApps
			if tc.softwareExcepted {
				newFleetSoftware = ""
				appConf, err := s.DS.AppConfig(ctx)
				require.NoError(t, err)
				appConf.GitOpsConfig.Exceptions.Software = true
				require.NoError(t, s.DS.SaveAppConfig(ctx, appConf))
				defer func() {
					appConf.GitOpsConfig.Exceptions.Software = false
					require.NoError(t, s.DS.SaveAppConfig(ctx, appConf))
				}()
			}
			require.ErrorContains(t, run(global(tc.newTokens), fleetFile(tc.policies+addedPolicy, tc.newSoftware), newFleetFile(0, newFleetSoftware)),
				"host expiry window must be a positive number")
			requireApps(tc.wantFailed)
			// Only the App Store apps wait for the token, the rest of the fleet's file is applied.
			mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
				var added int
				err := sqlx.GetContext(ctx, q, &added, `SELECT COUNT(*) FROM policies WHERE name = 'Added policy'`)
				require.Equal(t, 1, added)
				return err
			})

			require.NoError(t, run(global(tc.newTokens), fleetFile(tc.policies+addedPolicy, tc.newSoftware), newFleetFile(30, newFleetSoftware)))
			requireApps(tc.want)
		})
	}
}

func (s *enterpriseIntegrationGitopsTestSuite) TestDisallowSoftwareSetupExperience() {
	t := s.T()
	ctx := context.Background()

	originalAppConfig, err := s.DS.AppConfig(ctx)
	require.NoError(t, err)
	t.Cleanup(func() {
		err = s.DS.SaveAppConfig(ctx, originalAppConfig)
		require.NoError(t, err)
	})

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)
	test.CreateInsertGlobalVPPToken(t, s.DS)
	teamName := uuid.NewString()

	bootstrapServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "testdata/signed.pkg")
	}))
	defer bootstrapServer.Close()

	// The global template includes VPP token assignment to the team
	// The location "Jungle" comes from test.CreateInsertGlobalVPPToken
	globalTemplate := `agent_options:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
  - secret: foobar
  mdm:
    volume_purchasing_program:
      - location: Jungle
        fleets:
          - %s
policies:
controls:
queries:
`

	testVPP := `
controls:
  setup_experience:
    macos_bootstrap_package: %s
    macos_manual_agent_install: true
software:
  app_store_apps:
    - app_store_id: "2"
      platform: darwin
      setup_experience: true
    - app_store_id: "2"
      platform: ios
      setup_experience: true
    - app_store_id: "2"
      platform: ipados
      setup_experience: true
queries:
policies:
agent_options:
name: %s
settings:
  %s
`

	//nolint:gosec // test code
	testPackages := `
controls:
  setup_experience:
    macos_bootstrap_package: %s
    macos_manual_agent_install: true
software:
  app_store_apps:
  packages:
    - url: ${SOFTWARE_INSTALLER_URL}/dummy_installer.pkg
      setup_experience: true
queries:
policies:
agent_options:
name: %s
settings:
  %s
`

	testCases := []struct {
		VPPTeam      string
		testName     string
		teamName     string
		teamTemplate string
		teamSettings string
		errContains  *string
	}{
		{
			testName:     "All VPP with setup experience",
			VPPTeam:      "All fleets",
			teamName:     teamName,
			teamTemplate: testVPP,
			teamSettings: `secrets: [{"secret":"enroll_secret"}]`,
			errContains:  ptr.String("Couldn't edit software."),
		},
		{
			testName:     "Packages fail",
			VPPTeam:      "All fleets",
			teamName:     teamName,
			teamTemplate: testPackages,
			teamSettings: `secrets: [{"secret":"enroll_secret"}]`,
			errContains:  new(`"setup_experience" cannot be used for macOS software if "macos_manual_agent_install" is enabled.`),
		},
		{
			testName:     "No team VPP",
			VPPTeam:      "Unassigned",
			teamName:     "Unassigned",
			teamTemplate: testVPP,
			errContains:  ptr.String("Couldn't edit software."),
		},
		{
			testName:     "No team Installers",
			VPPTeam:      "Unassigned",
			teamName:     "Unassigned",
			teamTemplate: testPackages,
			errContains:  new(`"setup_experience" cannot be used for macOS software if "macos_manual_agent_install" is enabled.`),
		},
		// left out more possible combinations of setup experience being set for different platforms
	}
	for _, tc := range testCases {
		t.Run(tc.testName, func(t *testing.T) {
			globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
			require.NoError(t, err)
			globalYAML := fmt.Sprintf(globalTemplate, tc.VPPTeam)
			_, err = globalFile.WriteString(globalYAML)
			require.NoError(t, err)
			err = globalFile.Close()
			require.NoError(t, err)
			teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
			require.NoError(t, err)
			_, err = fmt.Fprintf(teamFile, tc.teamTemplate, bootstrapServer.URL, tc.teamName, tc.teamSettings)
			require.NoError(t, err)
			err = teamFile.Close()
			require.NoError(t, err)

			teamFileName := teamFile.Name()

			if tc.VPPTeam == "Unassigned" {
				noTeamFilePath := filepath.Join(filepath.Dir(teamFile.Name()), "unassigned.yml")
				err = os.Rename(teamFile.Name(), noTeamFilePath)
				require.NoError(t, err)
				teamFileName = noTeamFilePath
			}

			t.Setenv("FLEET_URL", s.Server.URL)
			testing_utils.StartSoftwareInstallerServer(t)
			testing_utils.StartAndServeVPPServer(t)

			// Don't attempt dry runs because they would not actually create the team, so the config would not be found
			_, err = fleetctltest.RunAppNoChecks([]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFileName})

			if tc.errContains != nil {
				require.ErrorContains(t, err, *tc.errContains)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func (s *enterpriseIntegrationGitopsTestSuite) TestConfigurationProfileEscaping() {
	t := s.T()
	ctx := context.Background()
	tempDir := t.TempDir()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	// Get the testdata mobileconfig profile
	_, currentFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	profile, err := os.ReadFile(filepath.Join(filepath.Dir(currentFile), "testdata", "apple-profile.mobileconfig"))
	require.NoError(t, err)
	profilePath := filepath.Join(tempDir, "apple-profile.mobileconfig")
	require.NoError(t, os.WriteFile(profilePath, profile, 0o644))

	const secretPasswordValue = "custom&password<tag>"
	t.Setenv("FLEET_SECRET_PASSWORD", secretPasswordValue)
	t.Setenv("API_KEY", "my-api-key&value")
	t.Setenv("FLEET_URL", s.Server.URL)

	gitopsConfig := fmt.Sprintf(`
org_settings:
  server_settings:
    server_url: %s
  org_info:
    org_name: Fleet
  secrets:
    - secret: test_secret
agent_options:
controls:
  apple_settings:
    configuration_profiles:
      - path: %s
policies:
reports:
`, s.Server.URL, profilePath)

	configPath := filepath.Join(tempDir, "gitops.yml")
	require.NoError(t, os.WriteFile(configPath, []byte(gitopsConfig), 0o644)) //nolint:gosec

	// Run gitops
	_ = fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", configPath})

	// Verify the stored profile in the DB, based on my testing these vars are okay as they are not host-specific and we can avoid enrolling a host and checking the host specific payload.
	profiles, err := s.DS.ListMDMAppleConfigProfiles(ctx, nil)
	require.NoError(t, err)

	var storedProfile *fleet.MDMAppleConfigProfile
	for _, p := range profiles {
		if strings.Contains(p.Identifier, "fleet.9913C522") {
			storedProfile = p
			break
		}
	}
	require.NotNil(t, storedProfile, "should find the uploaded profile")
	profileBody := string(storedProfile.Mobileconfig)

	// $FLEET_SECRET_PASSWORD should NOT be expanded, as it will be expanded server-side
	assert.Contains(t, profileBody, "$FLEET_SECRET_PASSWORD",
		"stored profile should still contain the FLEET_SECRET_ placeholder")
	// $API_KEY should be expanded and its value should have been escaped during gitops
	assert.Contains(t, profileBody, "my-api-key&amp;value",
		"stored profile should have the expanded $API_KEY value")
	assert.NotContains(t, profileBody, "$API_KEY",
		"stored profile should not contain the $API_KEY variable reference")

	// Verify the secret was saved to the server unescaped, to avoid double encoding secrets.
	secrets, err := s.DS.GetSecretVariables(ctx, []string{"PASSWORD"})
	require.NoError(t, err)
	require.Len(t, secrets, 1)
	assert.Equal(t, secretPasswordValue, secrets[0].Value,
		"secret should be stored as the raw value (not XML-escaped)")
}

// TestJSONConfigurationProfileEscaping covers issue #38013 — JSON profiles
// (Apple DDM declarations) must have variable values JSON-escaped at expansion
// time, while the underlying secret is still stored on the server unescaped.
func (s *enterpriseIntegrationGitopsTestSuite) TestJSONConfigurationProfileEscaping() {
	t := s.T()
	ctx := context.Background()
	tempDir := t.TempDir()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	const (
		declIdentifier     = "com.fleetdm.json.escape.test"
		secretPasswordName = "JSON_ESCAPE_PASSWORD"

		// Values contain characters that break naive JSON string interpolation
		// (double quote, backslash, and XML-significant chars for completeness).
		secretPasswordValue = `custom"password\tag&<>` //nolint:gosec // G101: test fixture, not a credential
		apiKeyValue         = `my"api&key\v`           //nolint:gosec // G101: test fixture, not a credential
	)

	t.Setenv("FLEET_SECRET_"+secretPasswordName, secretPasswordValue)
	t.Setenv("API_KEY", apiKeyValue)
	t.Setenv("FLEET_URL", s.Server.URL)

	declPath := filepath.Join(tempDir, "decl.json")
	declBody := fmt.Sprintf(`{
		"Type": "com.apple.configuration.management.test",
		"Identifier": %q,
		"Payload": {
			"Password": "$FLEET_SECRET_%s",
			"ApiKey": "$API_KEY"
		}
	}`, declIdentifier, secretPasswordName)
	require.NoError(t, os.WriteFile(declPath, []byte(declBody), 0o644)) //nolint:gosec

	gitopsConfig := fmt.Sprintf(`
org_settings:
  server_settings:
    server_url: %s
  org_info:
    org_name: Fleet
  secrets:
    - secret: json_escape_test_secret
agent_options:
controls:
  apple_settings:
    configuration_profiles:
      - path: %s
policies:
reports:
`, s.Server.URL, declPath)

	configPath := filepath.Join(tempDir, "gitops.yml")
	require.NoError(t, os.WriteFile(configPath, []byte(gitopsConfig), 0o644)) //nolint:gosec

	// Before the fix, this run would fail with
	// "Declaration profiles should include valid JSON."
	_ = fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", configPath})

	// Retrieve the stored declaration by listing profiles and matching on identifier.
	profs, _, err := s.DS.ListMDMConfigProfiles(ctx, nil, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
	require.NoError(t, err)
	var declUUID string
	for _, p := range profs {
		if p.Platform == "darwin" && p.Identifier == declIdentifier {
			declUUID = p.ProfileUUID
			break
		}
	}
	require.NotEmpty(t, declUUID, "uploaded declaration should be listed")

	decl, err := s.DS.GetMDMAppleDeclaration(ctx, declUUID)
	require.NoError(t, err)
	stored := string(decl.RawJSON)

	// Stored bytes must be valid JSON — this is the regression guard for #38013.
	var parsed map[string]any
	require.NoError(t, json.Unmarshal(decl.RawJSON, &parsed),
		"stored declaration must be valid JSON")

	// $FLEET_SECRET_* placeholder must be stored literally; it is expanded
	// server-side at delivery time so secrets are never double-encoded.
	assert.Contains(t, stored, "$FLEET_SECRET_"+secretPasswordName,
		"stored declaration should still contain the FLEET_SECRET_ placeholder")

	// $API_KEY must be JSON-escaped: `"` → `\"`, `\` → `\\`.
	payload, ok := parsed["Payload"].(map[string]any)
	require.True(t, ok, "Payload should be an object")
	assert.Equal(t, apiKeyValue, payload["ApiKey"],
		"ApiKey should round-trip to the raw env var value after JSON parse")
	assert.NotContains(t, stored, "$API_KEY",
		"stored declaration should not contain the unexpanded $API_KEY reference")

	// The custom secret must be stored raw so server-side expansion doesn't double-encode it.
	dbSecrets, err := s.DS.GetSecretVariables(ctx, []string{secretPasswordName})
	require.NoError(t, err)
	require.Len(t, dbSecrets, 1)
	assert.Equal(t, secretPasswordValue, dbSecrets[0].Value,
		"secret should be stored as the raw value (not JSON-escaped)")
}

// TestGitOpsSoftwareWithEnvVarInstalledByPolicy tests that a software package
// with an environment variable in the URL can be referenced by a policy to be
// installed automatically.
func (s *enterpriseIntegrationGitopsTestSuite) TestGitOpsSoftwareWithEnvVarInstalledByPolicy() {
	t := s.T()
	ctx := t.Context()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	const (
		globalTemplate = `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`

		noTeamTemplate = `name: Unassigned
controls:
policies:
  - description: Test policy.
    install_software:
      package_path: ./lib/ruby.yml
    name: Install ruby
    platform: linux
    query: SELECT 1 FROM file WHERE path = "/usr/local/bin/ruby";
    resolution: Install ruby.
software:
  packages:
    - path: ./lib/ruby.yml
`

		packageTemplate = `- url: ${CUSTOM_SOFTWARE_INSTALLER_URL}/ruby.deb`

		fleetTemplate = `
controls:
software:
  packages:
    - path: ./lib/ruby.yml
reports:
policies:
  - description: Test policy.
    install_software:
      package_path: ./lib/ruby.yml
    name: Install team ruby
    platform: linux
    query: SELECT 1 FROM file WHERE path = "/usr/local/bin/ruby";
    resolution: Install ruby.
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
`
	)

	tempDir := t.TempDir()

	globalFile := filepath.Join(tempDir, "global.yml")
	err := os.WriteFile(globalFile, []byte(globalTemplate), 0o644) //nolint:gosec
	require.NoError(t, err)

	noTeamFile := filepath.Join(tempDir, "unassigned.yml")
	err = os.WriteFile(noTeamFile, []byte(noTeamTemplate), 0o644)
	require.NoError(t, err)

	fleetName := uuid.NewString()
	fleetFile := filepath.Join(tempDir, "fleet.yml")
	err = os.WriteFile(fleetFile, fmt.Appendf(nil, fleetTemplate, fleetName), 0o644)
	require.NoError(t, err)

	pkgFile := filepath.Join(tempDir, "lib", "ruby.yml")
	err = os.MkdirAll(filepath.Dir(pkgFile), 0o755)
	require.NoError(t, err)
	err = os.WriteFile(pkgFile, []byte(packageTemplate), 0o644)
	require.NoError(t, err)

	// Set the required environment variables
	t.Setenv("FLEET_URL", s.Server.URL)
	testing_utils.StartSoftwareInstallerServer(t)

	// Apply configs, installer URL env var is not defined yet
	_, err = fleetctltest.RunAppNoChecks([]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", noTeamFile, "-f", fleetFile, "--dry-run"})
	require.ErrorContains(t, err, `environment variable "CUSTOM_SOFTWARE_INSTALLER_URL" not set`)
	_, err = fleetctltest.RunAppNoChecks([]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", noTeamFile, "-f", fleetFile})
	require.ErrorContains(t, err, `environment variable "CUSTOM_SOFTWARE_INSTALLER_URL" not set`)

	// define the URL env var and apply again, should succeed
	t.Setenv("CUSTOM_SOFTWARE_INSTALLER_URL", os.Getenv("SOFTWARE_INSTALLER_URL"))
	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", noTeamFile, "-f", fleetFile, "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", noTeamFile, "-f", fleetFile}))

	// no-team has a ruby custom installer
	titles, _, _, err := s.DS.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{AvailableForInstall: true, TeamID: ptr.Uint(0)}, fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)
	require.Len(t, titles, 1)
	require.Equal(t, "ruby", titles[0].Name)
	require.NotNil(t, titles[0].SoftwarePackage)
	installer, err := s.DS.GetSoftwareInstallerMetadataByTeamAndTitleID(ctx, nil, titles[0].ID, false)
	require.NoError(t, err)

	tmPols, err := s.DS.ListMergedTeamPolicies(ctx, 0, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, tmPols, 1)
	require.Equal(t, "Install ruby", tmPols[0].Name)
	require.NotNil(t, tmPols[0].SoftwareInstallerID)
	require.Equal(t, installer.InstallerID, *tmPols[0].SoftwareInstallerID)

	// Get the team ID
	tm, err := s.DS.TeamByName(ctx, fleetName)
	require.NoError(t, err)

	// team has a ruby custom installer
	titles, _, _, err = s.DS.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{AvailableForInstall: true, TeamID: &tm.ID}, fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)
	require.Len(t, titles, 1)
	require.Equal(t, "ruby", titles[0].Name)
	require.NotNil(t, titles[0].SoftwarePackage)
	installer, err = s.DS.GetSoftwareInstallerMetadataByTeamAndTitleID(ctx, &tm.ID, titles[0].ID, false)
	require.NoError(t, err)

	tmPols, err = s.DS.ListMergedTeamPolicies(ctx, tm.ID, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, tmPols, 1)
	require.Equal(t, "Install team ruby", tmPols[0].Name)
	require.NotNil(t, tmPols[0].SoftwareInstallerID)
	require.Equal(t, installer.InstallerID, *tmPols[0].SoftwareInstallerID)
}

// TestOmittedTopLevelKeysGlobal verifies that omitting top-level keys from a global
// gitops file clears the corresponding settings (e.g. policies, agent_options).
func (s *enterpriseIntegrationGitopsTestSuite) TestOmittedTopLevelKeysGlobal() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)
	t.Setenv("FLEET_URL", s.Server.URL)

	// Step 1: Apply a full global config with policies, agent_options, controls, and reports.
	const fullGlobalConfig = `
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
    - secret: boofar
agent_options:
  config:
    options:
      pack_delimiter: /
controls:
  enable_disk_encryption: true
policies:
  - name: Test Global Policy
    query: SELECT 1;
reports:
  - name: Test Global Report
    query: SELECT 1;
    automations_enabled: false
labels:
  - name: Test Global Label
    label_membership_type: dynamic
    query: SELECT 1
`
	fullFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = fullFile.WriteString(fullGlobalConfig)
	require.NoError(t, err)
	require.NoError(t, fullFile.Close())

	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", fullFile.Name()}))

	// Verify policy, agent_options, controls, and reports were applied.
	policies, err := s.DS.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, policies, 1)
	require.Equal(t, "Test Global Policy", policies[0].Name)

	appCfg, err := s.DS.AppConfig(ctx)
	require.NoError(t, err)
	require.NotNil(t, appCfg.AgentOptions)
	require.Contains(t, string(*appCfg.AgentOptions), "pack_delimiter")
	require.True(t, appCfg.MDM.EnableDiskEncryption.Value)

	queries, _, _, _, err := s.DS.ListQueries(ctx, fleet.ListQueryOptions{})
	require.NoError(t, err)
	require.Len(t, queries, 1)
	require.Equal(t, "Test Global Report", queries[0].Name)

	globalSecrets, err := s.DS.GetEnrollSecrets(ctx, nil)
	require.NoError(t, err)
	require.Len(t, globalSecrets, 1)
	require.Equal(t, "boofar", globalSecrets[0].Secret)

	labels, err := s.DS.LabelsByName(ctx, []string{"Test Global Label"}, fleet.TeamFilter{})
	require.NoError(t, err)
	require.Len(t, labels, 1)

	// Step 2: Apply a minimal global config that omits policies, agent_options, reports, labels.
	const minimalGlobalConfig = `
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
`
	minimalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = minimalFile.WriteString(minimalGlobalConfig)
	require.NoError(t, err)
	require.NoError(t, minimalFile.Close())

	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", minimalFile.Name()}))

	// Verify policies were cleared.
	policies, err = s.DS.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, policies, 0)

	appCfg, err = s.DS.AppConfig(ctx)
	require.NoError(t, err)

	// Verify agent_options were cleared (set to null).
	require.Nil(t, appCfg.AgentOptions)

	// Verify controls were cleared (disk encryption reverts to false).
	require.False(t, appCfg.MDM.EnableDiskEncryption.Value)

	// Verify reports were cleared.
	queries, _, _, _, err = s.DS.ListQueries(ctx, fleet.ListQueryOptions{})
	require.NoError(t, err)
	require.Len(t, queries, 0)

	// Verify secrets are cleared.
	globalSecrets, err = s.DS.GetEnrollSecrets(ctx, nil)
	require.NoError(t, err)
	require.Len(t, globalSecrets, 0)

	// Verify labels are cleared.
	labels, err = s.DS.LabelsByName(ctx, []string{"Test Global Label"}, fleet.TeamFilter{})
	require.NoError(t, err)
	require.Len(t, labels, 0)
}

// TestGitOpsPolicyLabelScopes verifies that policies applied via GitOps can combine
// one include scope (any/all) with one exclude scope (any/all) — including the premium
// labels_exclude_all scope — and that conflicting include/exclude scopes are rejected.
func (s *enterpriseIntegrationGitopsTestSuite) TestGitOpsPolicyLabelScopes() {
	t := s.T()
	ctx := t.Context()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)
	t.Setenv("FLEET_URL", s.Server.URL)

	tempDir := t.TempDir()
	fleetName := "Label Scopes " + uuid.NewString()

	// The global file defines the labels referenced by both the global and team
	// policies, plus a global policy that combines an include scope (any) with the
	// premium exclude scope (all).
	globalConfig := `
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
    - secret: label_scopes_secret
agent_options:
controls:
reports:
labels:
  - name: Label A
    label_membership_type: dynamic
    query: SELECT 1
  - name: Label B
    label_membership_type: dynamic
    query: SELECT 1
  - name: Label C
    label_membership_type: dynamic
    query: SELECT 1
policies:
  - name: Global Combined Scope
    query: SELECT 1;
    labels_include_any:
      - Label A
    labels_exclude_all:
      - Label B
      - Label C
`
	globalFile := filepath.Join(tempDir, "global.yml")
	require.NoError(t, os.WriteFile(globalFile, []byte(globalConfig), 0o644)) //nolint:gosec

	// The team file defines a team policy that combines an include scope (all) with
	// an exclude scope (any), referencing the globally-defined labels.
	teamConfig := fmt.Sprintf(`
name: %s
controls:
software:
reports:
agent_options:
settings:
  secrets:
    - secret: label_scopes_team_secret
policies:
  - name: Team Combined Scope
    query: SELECT 1;
    labels_include_all:
      - Label A
      - Label B
    labels_exclude_any:
      - Label C
`, fleetName)
	teamFile := filepath.Join(tempDir, "team.yml")
	require.NoError(t, os.WriteFile(teamFile, []byte(teamConfig), 0o644)) //nolint:gosec

	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", teamFile}))

	// The global policy persisted both its include_any and exclude_all scopes.
	globalPolicies, err := s.DS.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, globalPolicies, 1)
	gp := globalPolicies[0]
	require.Equal(t, "Global Combined Scope", gp.Name)
	require.Len(t, gp.LabelsIncludeAny, 1)
	require.Equal(t, "Label A", gp.LabelsIncludeAny[0].LabelName)
	require.Empty(t, gp.LabelsIncludeAll)
	require.Empty(t, gp.LabelsExcludeAny)
	require.Len(t, gp.LabelsExcludeAll, 2)
	require.ElementsMatch(t, []string{"Label B", "Label C"}, []string{gp.LabelsExcludeAll[0].LabelName, gp.LabelsExcludeAll[1].LabelName})

	// The team policy persisted both its include_all and exclude_any scopes.
	tm, err := s.DS.TeamByName(ctx, fleetName)
	require.NoError(t, err)
	teamPolicies, _, err := s.DS.ListTeamPolicies(ctx, tm.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, teamPolicies, 1)
	tp := teamPolicies[0]
	require.Equal(t, "Team Combined Scope", tp.Name)
	require.Empty(t, tp.LabelsIncludeAny)
	require.Len(t, tp.LabelsIncludeAll, 2)
	require.ElementsMatch(t, []string{"Label A", "Label B"}, []string{tp.LabelsIncludeAll[0].LabelName, tp.LabelsIncludeAll[1].LabelName})
	require.Len(t, tp.LabelsExcludeAny, 1)
	require.Equal(t, "Label C", tp.LabelsExcludeAny[0].LabelName)
	require.Empty(t, tp.LabelsExcludeAll)

	// A policy that specifies two include scopes is rejected.
	conflictConfig := `
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
    - secret: label_scopes_secret
agent_options:
controls:
reports:
labels:
  - name: Label A
    label_membership_type: dynamic
    query: SELECT 1
  - name: Label B
    label_membership_type: dynamic
    query: SELECT 1
policies:
  - name: Conflicting Scope
    query: SELECT 1;
    labels_include_any:
      - Label A
    labels_include_all:
      - Label B
`
	conflictFile := filepath.Join(tempDir, "conflict.yml")
	require.NoError(t, os.WriteFile(conflictFile, []byte(conflictConfig), 0o644)) //nolint:gosec
	_, err = fleetctltest.RunAppNoChecks([]string{"gitops", "--config", fleetctlConfig.Name(), "-f", conflictFile, "--dry-run"})
	require.ErrorContains(t, err, "at most one of labels_include_any or labels_include_all")
}

// TestOmittedTopLevelKeysFleet verifies that omitting top-level keys from a fleet
// gitops file clears the corresponding settings (e.g. policies, agent_options, settings).
func (s *enterpriseIntegrationGitopsTestSuite) TestOmittedTopLevelKeysFleet() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)
	t.Setenv("FLEET_URL", s.Server.URL)
	testing_utils.StartSoftwareInstallerServer(t)

	fleetName := "Test Omitted Keys " + uuid.NewString()

	// Step 1: Apply a full fleet config with policies, agent_options, controls, features, reports, and software.
	fullFleetConfig := fmt.Sprintf(`
name: %s
settings:
  secrets:
    - secret: foobar
  features:
    enable_host_users: false
agent_options:
  config:
    options:
      pack_delimiter: /
controls:
  enable_disk_encryption: true
policies:
  - name: Test Fleet Policy
    query: SELECT 1;
reports:
  - name: Test Fleet Report
    query: SELECT 1;
    automations_enabled: false
software:
  packages:
    - url: ${SOFTWARE_INSTALLER_URL}/ruby.deb
labels:
  - name: Test Fleet Label
    label_membership_type: dynamic
    query: SELECT 1

`, fleetName)

	fullFleetFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = fullFleetFile.WriteString(fullFleetConfig)
	require.NoError(t, err)
	require.NoError(t, fullFleetFile.Close())

	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(), "-f", fullFleetFile.Name(),
	}))

	// Verify policy, agent_options, controls, features, and reports were applied.
	fl, err := s.DS.TeamByName(ctx, fleetName)
	require.NoError(t, err)

	flPols, err := s.DS.ListMergedTeamPolicies(ctx, fl.ID, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, flPols, 1)
	require.Equal(t, "Test Fleet Policy", flPols[0].Name)

	require.NotNil(t, fl.Config.AgentOptions)
	require.Contains(t, string(*fl.Config.AgentOptions), "pack_delimiter")
	require.True(t, fl.Config.MDM.EnableDiskEncryption)
	require.False(t, fl.Config.Features.EnableHostUsers)

	flQueries, _, _, _, err := s.DS.ListQueries(ctx, fleet.ListQueryOptions{TeamID: &fl.ID})
	require.NoError(t, err)
	require.Len(t, flQueries, 1)
	require.Equal(t, "Test Fleet Report", flQueries[0].Name)

	flSecrets, err := s.DS.GetEnrollSecrets(ctx, &fl.ID)
	require.NoError(t, err)
	require.Len(t, flSecrets, 1)
	require.Equal(t, "foobar", flSecrets[0].Secret)

	titles, _, _, err := s.DS.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{AvailableForInstall: true, TeamID: &fl.ID},
		fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)
	require.Len(t, titles, 1)

	// Step 2: Apply a minimal fleet config that omits policies, agent_options, controls, reports, software, settings.
	minimalFleetConfig := fmt.Sprintf(`
name: %s
`, fleetName)

	minimalFleetFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = minimalFleetFile.WriteString(minimalFleetConfig)
	require.NoError(t, err)
	require.NoError(t, minimalFleetFile.Close())

	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(), "-f", minimalFleetFile.Name(),
	}))

	// Verify policies were cleared.
	flPols, err = s.DS.ListMergedTeamPolicies(ctx, fl.ID, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, flPols, 0)

	fl, err = s.DS.TeamByName(ctx, fleetName)
	require.NoError(t, err)

	// Verify agent_options were cleared (set to null).
	require.Nil(t, fl.Config.AgentOptions)

	// Verify controls were cleared (disk encryption reverts to false).
	require.False(t, fl.Config.MDM.EnableDiskEncryption)

	// Verify features reverted to defaults (enable_host_users defaults to true).
	require.True(t, fl.Config.Features.EnableHostUsers)

	// Verify reports were cleared.
	flQueries, _, _, _, err = s.DS.ListQueries(ctx, fleet.ListQueryOptions{TeamID: &fl.ID})
	require.NoError(t, err)
	require.Len(t, flQueries, 0)

	// Verify secrets are cleared.
	flSecrets, err = s.DS.GetEnrollSecrets(ctx, &fl.ID)
	require.NoError(t, err)
	require.Len(t, flSecrets, 0)

	// Verify software was cleared.
	titles, _, _, err = s.DS.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{AvailableForInstall: true, TeamID: &fl.ID},
		fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)
	require.Len(t, titles, 0)

	// Verify labels are cleared.
	labels, err := s.DS.LabelsByName(ctx, []string{"Test Fleet Label"}, fleet.TeamFilter{TeamID: &fl.ID})
	require.NoError(t, err)
	require.Len(t, labels, 0)
}

// TestFMALabelsIncludeAll tests that labels_include_all is correctly applied and
// cleared for Fleet Maintained Apps via gitops, for both no-team and a specific team.
func (s *enterpriseIntegrationGitopsTestSuite) TestFMALabelsIncludeAll() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	slug := fmt.Sprintf("foo%s/darwin", t.Name())
	lblName := "Label1" + t.Name()
	const (
		globalTemplate = `
agent_options:
labels:
  - name: %s
    label_membership_type: dynamic
    query: SELECT 1
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`
		noTeamTemplate = `name: Unassigned
controls:
policies:
software:
  fleet_maintained_apps:
    - slug: %s
%s
`
		teamTemplate = `
controls:
software:
  fleet_maintained_apps:
    - slug: %s
%s
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
`
	)
	const noLabels = ""

	withLabelsIncludeAll := fmt.Sprintf(`
      labels_include_all:
        - %s
`, lblName)

	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = fmt.Fprintf(globalFile, globalTemplate, lblName)
	require.NoError(t, err)
	err = globalFile.Close()
	require.NoError(t, err)

	noTeamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = fmt.Fprintf(noTeamFile, noTeamTemplate, slug, withLabelsIncludeAll)
	require.NoError(t, err)
	err = noTeamFile.Close()
	require.NoError(t, err)
	noTeamFilePath := filepath.Join(filepath.Dir(noTeamFile.Name()), "unassigned.yml")
	err = os.Rename(noTeamFile.Name(), noTeamFilePath)
	require.NoError(t, err)

	teamName := uuid.NewString()
	teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = fmt.Fprintf(teamFile, teamTemplate, slug, withLabelsIncludeAll, teamName)
	require.NoError(t, err)
	err = teamFile.Close()
	require.NoError(t, err)

	// Set the required environment variables
	t.Setenv("FLEET_URL", s.Server.URL)
	testing_utils.StartSoftwareInstallerServer(t)

	// Mock server to serve FMA installer bytes
	installerServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("foo"))
	}))
	defer installerServer.Close()

	// Mock server to serve the FMA manifest
	manifestServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		versions := []*ma.FMAManifestApp{
			{
				Version: "1.0",
				Queries: ma.FMAQueries{
					Exists: "SELECT 1 FROM osquery_info;",
				},
				InstallerURL:       installerServer.URL + "/foo.pkg",
				InstallScriptRef:   "fooscript",
				UninstallScriptRef: "fooscript",
				SHA256:             "no_check",
			},
		}
		manifest := ma.FMAManifestFile{
			Versions: versions,
			Refs:     map[string]string{"fooscript": "echo hello"},
		}
		err := json.NewEncoder(w).Encode(manifest)
		require.NoError(t, err)
	}))
	defer manifestServer.Close()

	dev_mode.SetOverride("FLEET_DEV_MAINTAINED_APPS_BASE_URL", manifestServer.URL, t)

	// Insert the FMA record so gitops can resolve the slug
	mysqltest.ExecAdhocSQL(t, s.DS, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO fleet_maintained_apps (name, slug, platform, unique_identifier)
			 VALUES (?, ?, 'darwin', ?)`, "foo"+t.Name(), slug, `com.example.foo`+t.Name())
		return err
	})

	// Apply configs — dry-run first, then real run
	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(),
		"-f", globalFile.Name(), "-f", noTeamFilePath, "-f", teamFile.Name(),
		"--dry-run",
	}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(),
		"-f", globalFile.Name(), "-f", noTeamFilePath, "-f", teamFile.Name(),
	}))

	// Retrieve the team so we have its ID
	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)

	// Locate the FMA installer for no-team and assert labels_include_all is set
	noTeamTitles, _, _, err := s.DS.ListSoftwareTitles(ctx,
		fleet.SoftwareTitleListOptions{AvailableForInstall: true, TeamID: ptr.Uint(0)},
		fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)
	require.Len(t, noTeamTitles, 1)
	noTeamTitleID := noTeamTitles[0].ID

	noTeamMeta, err := s.DS.GetSoftwareInstallerMetadataByTeamAndTitleID(ctx, nil, noTeamTitleID, false)
	require.NoError(t, err)
	require.Empty(t, noTeamMeta.LabelsIncludeAny)
	require.Empty(t, noTeamMeta.LabelsExcludeAny)
	require.Len(t, noTeamMeta.LabelsIncludeAll, 1)
	require.Equal(t, lblName, noTeamMeta.LabelsIncludeAll[0].LabelName)

	// Locate the FMA installer for the team and assert labels_include_all is set
	teamTitles, _, _, err := s.DS.ListSoftwareTitles(ctx,
		fleet.SoftwareTitleListOptions{TeamID: &team.ID},
		fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)
	require.Len(t, teamTitles, 1)
	teamTitleID := teamTitles[0].ID

	teamMeta, err := s.DS.GetSoftwareInstallerMetadataByTeamAndTitleID(ctx, &team.ID, teamTitleID, false)
	require.NoError(t, err)
	require.Empty(t, teamMeta.LabelsIncludeAny)
	require.Empty(t, teamMeta.LabelsExcludeAny)
	require.Len(t, teamMeta.LabelsIncludeAll, 1)
	require.Equal(t, lblName, teamMeta.LabelsIncludeAll[0].LabelName)

	// Now re-apply without labels_include_all and confirm they are cleared
	err = os.WriteFile(noTeamFilePath, fmt.Appendf(nil, noTeamTemplate, slug, noLabels), 0o644)
	require.NoError(t, err)
	err = os.WriteFile(teamFile.Name(), fmt.Appendf(nil, teamTemplate, slug, noLabels, teamName), 0o644)
	require.NoError(t, err)

	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(),
		"-f", globalFile.Name(), "-f", noTeamFilePath, "-f", teamFile.Name(),
		"--dry-run",
	}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{
		"gitops", "--config", fleetctlConfig.Name(),
		"-f", globalFile.Name(), "-f", noTeamFilePath, "-f", teamFile.Name(),
	}))

	// Labels should now be empty for no-team
	noTeamMeta, err = s.DS.GetSoftwareInstallerMetadataByTeamAndTitleID(ctx, nil, noTeamTitleID, false)
	require.NoError(t, err)
	require.Empty(t, noTeamMeta.LabelsIncludeAny)
	require.Empty(t, noTeamMeta.LabelsExcludeAny)
	require.Empty(t, noTeamMeta.LabelsIncludeAll)

	// Labels should now be empty for the team
	teamMeta, err = s.DS.GetSoftwareInstallerMetadataByTeamAndTitleID(ctx, &team.ID, teamTitleID, false)
	require.NoError(t, err)
	require.Empty(t, teamMeta.LabelsIncludeAny)
	require.Empty(t, teamMeta.LabelsExcludeAny)
	require.Empty(t, teamMeta.LabelsIncludeAll)
}

func (s *enterpriseIntegrationGitopsTestSuite) TestFleetGitopsDDMUnsupportedFleetVariable() {
	t := s.T()
	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	// Create a DDM declaration with an unsupported Fleet variable
	declDir := t.TempDir()
	declFile := path.Join(declDir, "decl-unsupported-var.json")
	err := os.WriteFile(declFile, []byte(`{
		"Type": "com.apple.configuration.management.test",
		"Identifier": "com.example.unsupported-var",
		"Payload": {"Value": "$FLEET_VAR_BOZO"}
	}`), 0o644)
	require.NoError(t, err)

	globalFile, err := os.CreateTemp(declDir, "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(fmt.Sprintf(`
agent_options:
controls:
  apple_settings:
    configuration_profiles:
      - path: %s
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
queries:
`, declFile))
	require.NoError(t, err)

	t.Setenv("FLEET_URL", s.Server.URL)

	// Applying a DDM declaration with an unsupported Fleet variable should fail
	_, err = fleetctltest.RunAppNoChecks([]string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name()})
	require.ErrorContains(t, err, "Fleet variable $FLEET_VAR_BOZO is not supported in DDM profiles")
}

func (s *enterpriseIntegrationGitopsTestSuite) TestManagedLocalAccount() {
	t := s.T()
	ctx := context.Background()

	originalAppConfig, err := s.DS.AppConfig(ctx)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, s.DS.SaveAppConfig(ctx, originalAppConfig))
	})

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)
	t.Setenv("FLEET_URL", s.Server.URL)

	const (
		globalConfig = `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`

		noTeamConfig = `name: Unassigned
controls:
  setup_experience:
    macos_managed_local_account_enabled: true
    macos_end_user_local_account_type: "standard"
policies:
software:
`

		teamConfig = `
controls:
  setup_experience:
    macos_managed_local_account_enabled: true
    macos_end_user_local_account_type: "none"
software:
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
`
	)

	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
		return p
	}

	globalFile := write("global.yml", globalConfig)
	noTeamFile := write("unassigned.yml", noTeamConfig)
	teamName := uuid.NewString()
	teamFile := write("team.yml", fmt.Sprintf(teamConfig, teamName))

	s.assertDryRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", noTeamFile, "-f", teamFile, "--dry-run"}))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", noTeamFile, "-f", teamFile}))

	appConfig, err := s.DS.AppConfig(ctx)
	require.NoError(t, err)
	assert.True(t, appConfig.MDM.MacOSSetup.EnableManagedLocalAccount.Valid)
	assert.True(t, appConfig.MDM.MacOSSetup.EnableManagedLocalAccount.Value)
	assert.True(t, appConfig.MDM.MacOSSetup.EndUserLocalAccountType.Valid)
	assert.Equal(t, "standard", appConfig.MDM.MacOSSetup.EndUserLocalAccountType.Value)

	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)
	assert.True(t, team.Config.MDM.MacOSSetup.EnableManagedLocalAccount.Value)
	assert.Equal(t, "none", team.Config.MDM.MacOSSetup.EndUserLocalAccountType.Value)

	// Omitted keys reset to their defaults.
	noTeamFile = write("unassigned.yml", "name: Unassigned\ncontrols:\npolicies:\nsoftware:\n")
	teamFile = write("team.yml", fmt.Sprintf("controls:\nsoftware:\nreports:\npolicies:\nagent_options:\nname: %s\nsettings:\n  secrets: [{\"secret\":\"enroll_secret\"}]\n", teamName))
	s.assertRealRunOutput(t, fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile, "-f", noTeamFile, "-f", teamFile}))

	appConfig, err = s.DS.AppConfig(ctx)
	require.NoError(t, err)
	assert.False(t, appConfig.MDM.MacOSSetup.EnableManagedLocalAccount.Value)
	assert.Equal(t, "admin", appConfig.MDM.MacOSSetup.EndUserLocalAccountType.Value)
	team, err = s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)
	assert.False(t, team.Config.MDM.MacOSSetup.EnableManagedLocalAccount.Value)
	assert.Equal(t, "admin", team.Config.MDM.MacOSSetup.EndUserLocalAccountType.Value)
}

// TestDryRunMacOSSetupScriptWithManualAgentInstallConflict tests that both
// dry-run and real gitops runs fail when macos_manual_agent_install is true and a
// macos_script is configured. Regression test for
// https://github.com/fleetdm/fleet/issues/34464
func (s *enterpriseIntegrationGitopsTestSuite) TestDryRunMacOSSetupScriptWithManualAgentInstallConflict() {
	t := s.T()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	bootstrapServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "testdata/signed.pkg")
	}))
	defer bootstrapServer.Close()

	t.Setenv("FLEET_URL", s.Server.URL)

	// Create a setup experience script file
	dir := t.TempDir()
	scriptFile, err := os.CreateTemp(dir, "*.sh")
	require.NoError(t, err)
	_, err = scriptFile.WriteString(`echo "setup script"`)
	require.NoError(t, err)
	err = scriptFile.Close()
	require.NoError(t, err)

	// Global config
	const globalTemplate = `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`

	t.Run("team", func(t *testing.T) {
		globalFile, err := os.CreateTemp(dir, "*.yml")
		require.NoError(t, err)
		_, err = globalFile.WriteString(globalTemplate)
		require.NoError(t, err)
		err = globalFile.Close()
		require.NoError(t, err)

		teamName := uuid.NewString()
		teamTemplate := `
controls:
  setup_experience:
    macos_bootstrap_package: %s
    macos_manual_agent_install: true
    macos_script: %s
software:
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
`
		teamFile, err := os.CreateTemp(dir, "*.yml")
		require.NoError(t, err)
		_, err = teamFile.WriteString(fmt.Sprintf(teamTemplate, bootstrapServer.URL, scriptFile.Name(), teamName))
		require.NoError(t, err)
		err = teamFile.Close()
		require.NoError(t, err)

		// Dry-run should fail with the macos_manual_agent_install conflict
		fleetctltest.RunAppCheckErr(t, []string{
			"gitops", "--config", fleetctlConfig.Name(),
			"-f", globalFile.Name(), "-f", teamFile.Name(),
			"--dry-run",
		}, "macos_manual_agent_install")

		// Actual run should also fail with the same conflict
		fleetctltest.RunAppCheckErr(t, []string{
			"gitops", "--config", fleetctlConfig.Name(),
			"-f", globalFile.Name(), "-f", teamFile.Name(),
		}, "macos_manual_agent_install")
	})

	t.Run("no team", func(t *testing.T) {
		globalFile, err := os.CreateTemp(dir, "*.yml")
		require.NoError(t, err)
		_, err = globalFile.WriteString(globalTemplate)
		require.NoError(t, err)
		err = globalFile.Close()
		require.NoError(t, err)

		noTeamTemplate := `name: Unassigned
policies:
controls:
  setup_experience:
    macos_manual_agent_install: true
    macos_script: %s
software:
`
		noTeamFile, err := os.CreateTemp(dir, "*.yml")
		require.NoError(t, err)
		_, err = noTeamFile.WriteString(fmt.Sprintf(noTeamTemplate, scriptFile.Name()))
		require.NoError(t, err)
		err = noTeamFile.Close()
		require.NoError(t, err)
		noTeamFilePath := filepath.Join(filepath.Dir(noTeamFile.Name()), "unassigned.yml")
		err = os.Rename(noTeamFile.Name(), noTeamFilePath)
		require.NoError(t, err)

		// Dry-run should fail with the macos_manual_agent_install conflict
		fleetctltest.RunAppCheckErr(t, []string{
			"gitops", "--config", fleetctlConfig.Name(),
			"-f", globalFile.Name(), "-f", noTeamFilePath,
			"--dry-run",
		}, "macos_manual_agent_install")

		// Actual run should also fail with the same conflict
		fleetctltest.RunAppCheckErr(t, []string{
			"gitops", "--config", fleetctlConfig.Name(),
			"-f", globalFile.Name(), "-f", noTeamFilePath,
		}, "macos_manual_agent_install")
	})
}

// test vpp apps and packages dont validate labels on a dry run (issue #45844)
func (s *enterpriseIntegrationGitopsTestSuite) TestGitOpsTeamLabelAndSoftwareSameApply() {
	t := s.T()
	ctx := context.Background()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	test.CreateInsertGlobalVPPToken(t, s.DS)
	vppTokens, err := s.DS.ListVPPTokens(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, vppTokens)

	teamName := uuid.NewString()
	team, err := s.DS.NewTeam(ctx, &fleet.Team{Name: teamName})
	require.NoError(t, err)
	_, err = s.DS.UpdateVPPTokenTeams(ctx, vppTokens[0].ID, []uint{team.ID})
	require.NoError(t, err)

	globalTemplate := fmt.Sprintf(`
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
  mdm:
    volume_purchasing_program:
      - location: Jungle
        fleets:
          - %s
policies:
reports:
`, teamName)

	teamTemplate := `
controls:
software:
  packages:
    - url: ${SOFTWARE_INSTALLER_URL}/ruby.deb
      labels_include_any:
        - new-team-label
  app_store_apps:
    - app_store_id: "1"
      platform: darwin
      labels_include_any:
        - new-team-label
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
labels:
  - name: new-team-label
    label_membership_type: manual
    hosts: []
`

	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(globalTemplate)
	require.NoError(t, err)
	require.NoError(t, globalFile.Close())

	teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = teamFile.WriteString(fmt.Sprintf(teamTemplate, teamName))
	require.NoError(t, err)
	require.NoError(t, teamFile.Close())

	t.Setenv("FLEET_URL", s.Server.URL)
	testing_utils.StartAndServeVPPServer(t)
	testing_utils.StartSoftwareInstallerServer(t)

	dryRunOutput := fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFile.Name(), "--dry-run"})
	require.Contains(t, dryRunOutput, "gitops dry run succeeded")

	realRunOutput := fleetctltest.RunAppForTest(t, []string{"gitops", "--config", fleetctlConfig.Name(), "-f", globalFile.Name(), "-f", teamFile.Name()})
	require.Contains(t, realRunOutput, "gitops succeeded")
}

func (s *enterpriseIntegrationGitopsTestSuite) TestMultiplePackagesRoundTrip() {
	t := s.T()
	ctx := context.Background()
	testing_utils.StartSoftwareInstallerServer(t)

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)

	const teamName = "roundtrip_multi"

	// Apply a team holding two custom packages of the same title (ruby, with
	// different content per architecture).
	// absolute path to a valid PNG fixture for the package icon
	_, currentFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	icon, err := os.ReadFile(filepath.Join(filepath.Dir(currentFile), "../../fleetctl/testdata/gitops/lib/icon.png"))
	require.NoError(t, err)

	// gitops validates that referenced labels exist, so create one to scope a package to
	_, err = s.DS.NewLabel(ctx, &fleet.Label{Name: "roundtrip_multi_label", Query: "SELECT 1"})
	require.NoError(t, err)

	applyDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(applyDir, "fleets"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(applyDir, "queries"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(applyDir, "scripts"), 0o755))
	// Only a file in fleets is applied, and it references files next to that directory.
	t.Chdir(applyDir)
	iconPath := filepath.Join(applyDir, "icon.png")
	require.NoError(t, os.WriteFile(iconPath, icon, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(applyDir, "queries", "ruby-preinstall.yml"), []byte("- query: SELECT 1 FROM osquery_info\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(applyDir, "scripts", "ruby-postinstall.sh"), []byte("#!/bin/sh\necho postinstall\n"), 0o644))
	teamFile := filepath.Join(applyDir, "fleets", "team.yml")
	require.NoError(t, os.WriteFile(teamFile, fmt.Appendf(nil, `
name: %s
settings:
  secrets:
    - secret: roundtrip_secret
agent_options:
controls:
policies:
queries:
software:
  packages:
    - url: ${SOFTWARE_INSTALLER_URL}/ruby.deb
      self_service: true
      pre_install_query:
        path: ../queries/ruby-preinstall.yml
      labels_include_all:
        - roundtrip_multi_label
      icon:
        path: %s
    - url: ${SOFTWARE_INSTALLER_URL}/ruby_variant.deb
      categories:
        - "🔐 Security"
      post_install_script:
        path: ../scripts/ruby-postinstall.sh
`, teamName, iconPath), 0o644))

	_, err = fleetctltest.RunAppNoChecks([]string{"gitops", "--config", fleetctlConfig.Name(), "-f", teamFile})
	require.NoError(t, err)

	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)

	// find the title that ended up with both packages
	titleID := uint(0)
	titles, _, _, err := s.DS.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{TeamID: &team.ID}, fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(t, err)
	for _, tl := range titles {
		p, err := s.DS.GetSoftwarePackagesByTeamAndTitleID(ctx, &team.ID, tl.ID)
		require.NoError(t, err)
		if len(p) == 2 {
			titleID = tl.ID
		}
	}
	require.NotZero(t, titleID, "the two packages should resolve to one title")

	// assertPackages checks the per-package fields that ride through apply and re-apply:
	// ruby.deb keeps self_service, a pre-install query, and a scope label; ruby_variant.deb
	// keeps a category and a post-install script.
	assertPackages := func(pkgs []*fleet.SoftwareInstaller) {
		require.True(t, pkgs[0].SelfService)
		require.False(t, pkgs[1].SelfService)
		require.Equal(t, "SELECT 1 FROM osquery_info", pkgs[0].PreInstallQuery)
		require.Empty(t, pkgs[1].PreInstallQuery)
		require.Len(t, pkgs[0].LabelsIncludeAll, 1)
		require.Equal(t, "roundtrip_multi_label", pkgs[0].LabelsIncludeAll[0].LabelName)
		require.Equal(t, "#!/bin/sh\necho postinstall\n", pkgs[1].PostInstallScript)
		cats, err := s.DS.GetCategoriesForSoftwareInstallers(ctx, []uint{pkgs[1].InstallerID})
		require.NoError(t, err)
		require.Equal(t, []string{"🔐 Security"}, cats[pkgs[1].InstallerID])
		// the icon is title-level, so it is fetched once from the title metadata
		meta, err := s.DS.GetSoftwareInstallerMetadataByTeamAndTitleID(ctx, &team.ID, titleID, false)
		require.NoError(t, err)
		require.NotNil(t, meta.IconUrl)
	}

	// first-added first
	pkgs, err := s.DS.GetSoftwarePackagesByTeamAndTitleID(ctx, &team.ID, titleID)
	require.NoError(t, err)
	require.Len(t, pkgs, 2)
	firstID, secondID := pkgs[0].InstallerID, pkgs[1].InstallerID
	assertPackages(pkgs)

	// generate the team's config back out (needs an admin to read config), with real
	// secrets so it re-applies cleanly
	admin := fleet.User{
		Name:       "Admin " + uuid.NewString(),
		Email:      uuid.NewString() + "@example.com",
		GlobalRole: new(fleet.RoleAdmin),
	}
	require.NoError(t, admin.SetPassword(test.GoodPassword, 10, 10))
	_, err = s.DS.NewUser(ctx, &admin)
	require.NoError(t, err)
	adminConfig := s.createFleetctlConfig(t, admin)

	genDir := t.TempDir()
	_, err = fleetctltest.RunAppNoChecks([]string{"generate-gitops", "--config", adminConfig.Name(), "--fleet", teamName, "--dir", genDir, "--insecure"})
	require.NoError(t, err)

	genTeamFiles, err := filepath.Glob(filepath.Join(genDir, "fleets", "*.yml"))
	require.NoError(t, err)
	require.Len(t, genTeamFiles, 1)

	// re-applying the generated output keeps the same two packages, ids, and per-package fields
	t.Chdir(genDir)
	_, err = fleetctltest.RunAppNoChecks([]string{"gitops", "--config", fleetctlConfig.Name(), "-f", genTeamFiles[0]})
	require.NoError(t, err)

	pkgs, err = s.DS.GetSoftwarePackagesByTeamAndTitleID(ctx, &team.ID, titleID)
	require.NoError(t, err)
	require.Len(t, pkgs, 2)
	require.Equal(t, firstID, pkgs[0].InstallerID)
	require.Equal(t, secondID, pkgs[1].InstallerID)
	assertPackages(pkgs)

	// generating again from the re-applied state yields byte-identical files: the
	// round-trip is stable, so re-applying the generated config produced no diff
	genDir2 := t.TempDir()
	_, err = fleetctltest.RunAppNoChecks([]string{"generate-gitops", "--config", adminConfig.Name(), "--fleet", teamName, "--dir", genDir2, "--insecure"})
	require.NoError(t, err)

	readTree := func(dir string) map[string]string {
		files := map[string]string{}
		require.NoError(t, filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
			require.NoError(t, err)
			if info.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(dir, p)
			require.NoError(t, err)
			b, err := os.ReadFile(p) //nolint:gosec // reading generated files under t.TempDir()
			require.NoError(t, err)
			files[rel] = string(b)
			return nil
		}))
		return files
	}
	require.Equal(t, readTree(genDir), readTree(genDir2))
}

func (s *enterpriseIntegrationGitopsTestSuite) TestOmittedSettingsResetToDefaults() {
	t := s.T()
	ctx := t.Context()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)
	t.Setenv("FLEET_URL", s.Server.URL)

	globalFile := s.writeConfigFile(t, `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
policies:
reports:
`)
	teamName := uuid.NewString()
	teamSecret := uuid.NewString()
	teamFile := s.writeConfigFile(t, fmt.Sprintf(`
name: %s
agent_options:
controls:
policies:
reports:
software:
settings:
  secrets: [{"secret":"%s"}]
`, teamName, teamSecret))
	blankKeysGlobalFile := s.writeConfigFile(t, `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
    report_cap:
  org_info:
    org_name: Fleet
  secrets:
  host_expiry_settings:
  smtp_settings:
  gitops:
policies:
reports:
`)
	noOrgInfoGlobalFile := s.writeConfigFile(t, `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  secrets:
policies:
reports:
`)
	blankKeysTeamFile := s.writeConfigFile(t, fmt.Sprintf(`
name: %s
agent_options:
controls:
policies:
reports:
software:
settings:
  secrets: [{"secret":"%s"}]
  host_expiry_settings:
`, teamName, teamSecret))

	run := func(args ...string) string {
		return fleetctltest.RunAppForTest(t, append([]string{"gitops", "--config", fleetctlConfig.Name()}, args...))
	}

	run("-f", globalFile, "-f", teamFile)
	team, err := s.DS.TeamByName(ctx, teamName)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.DS.DeleteTeam(context.WithoutCancel(ctx), team.ID) })

	defaults, err := s.DS.AppConfig(ctx)
	require.NoError(t, err)

	setNonDefaults := func() {
		ac, err := s.DS.AppConfig(ctx)
		require.NoError(t, err)
		ac.OrgInfo.ContactURL = "https://example.com/contact"
		ac.OrgInfo.OrgLogoURLDarkMode = "https://example.com/logo.png"
		ac.OrgInfo.OrgLogoURLLightMode = "https://example.com/logo-light.png"
		ac.ServerSettings.LiveQueryDisabled = true
		ac.ServerSettings.DebugHostIDs = []uint{1, 2}
		ac.ServerSettings.DeferredSaveHost = true
		ac.ServerSettings.QueryReportsDisabled = true
		ac.ServerSettings.AIFeaturesDisabled = true
		ac.ServerSettings.MCPDisabled = true
		ac.ServerSettings.QueryReportCap = 4321
		ac.SMTPSettings = &fleet.SMTPSettings{
			SMTPSenderAddress: "a@example.com", SMTPServer: "smtp.example.com", SMTPPort: 2525,
			SMTPAuthenticationType: fleet.AuthTypeNameNone, SMTPUserName: "u", SMTPPassword: "p", SMTPDomain: "example.com",
		}
		ac.HostExpirySettings = fleet.HostExpirySettings{HostExpiryEnabled: true, HostExpiryWindow: 33}
		ac.ActivityExpirySettings = fleet.ActivityExpirySettings{ActivityExpiryEnabled: true, ActivityExpiryWindow: 44, PreserveHostActivitiesOnReenrollment: true}
		ac.FleetDesktop.TransparencyURL = "https://example.com/transparency"
		ac.FleetDesktop.AlternativeBrowserHost = "browser.example.com"
		ac.WebhookSettings.Interval = fleet.Duration{Duration: 7 * time.Hour}
		ac.WebhookSettings.ActivitiesWebhook = fleet.ActivitiesWebhookSettings{Enable: true, DestinationURL: "https://example.com/act"}
		ac.WebhookSettings.HostStatusWebhook = fleet.HostStatusWebhookSettings{Enable: true, DestinationURL: "https://example.com/hs", HostPercentage: 12, DaysCount: 3}
		ac.WebhookSettings.FailingPoliciesWebhook = fleet.FailingPoliciesWebhookSettings{
			Enable: true, DestinationURL: "https://example.com/fp", HostBatchSize: 9,
		}
		ac.WebhookSettings.VulnerabilitiesWebhook = fleet.VulnerabilitiesWebhookSettings{Enable: true, DestinationURL: "https://example.com/vuln", HostBatchSize: 8}
		ac.GitOpsConfig.GitopsModeEnabled = true
		ac.GitOpsConfig.RepositoryURL = "https://example.com/repo"
		require.NoError(t, s.DS.SaveAppConfig(ctx, ac))

		tm, err := s.DS.TeamByName(ctx, teamName)
		require.NoError(t, err)
		tm.Config.HostExpirySettings = fleet.HostExpirySettings{HostExpiryEnabled: true, HostExpiryWindow: 55}
		_, err = s.DS.SaveTeam(ctx, tm)
		require.NoError(t, err)
	}

	assertDefaults := func() {
		ac, err := s.DS.AppConfig(ctx)
		require.NoError(t, err)
		assert.Equal(t, defaults.OrgInfo, ac.OrgInfo)
		assert.Equal(t, defaults.ServerSettings, ac.ServerSettings)
		assert.Equal(t, defaults.SMTPSettings, ac.SMTPSettings)
		assert.Equal(t, defaults.HostExpirySettings, ac.HostExpirySettings)
		assert.Equal(t, defaults.ActivityExpirySettings, ac.ActivityExpirySettings)
		assert.Equal(t, defaults.FleetDesktop, ac.FleetDesktop)
		assert.Equal(t, defaults.WebhookSettings, ac.WebhookSettings)
		assert.False(t, ac.GitOpsConfig.GitopsModeEnabled)
		assert.Empty(t, ac.GitOpsConfig.RepositoryURL)

		tm, err := s.DS.TeamByName(ctx, teamName)
		require.NoError(t, err)
		assert.Equal(t, fleet.HostExpirySettings{}, tm.Config.HostExpirySettings)
	}

	for _, c := range []struct {
		name               string
		globalFile, teamFn string
	}{
		{"keys omitted", globalFile, teamFile},
		{"keys blank", blankKeysGlobalFile, blankKeysTeamFile},
		{"org_info omitted", noOrgInfoGlobalFile, teamFile},
	} {
		t.Run(c.name, func(t *testing.T) {
			setNonDefaults()

			dryRunOutput := run("-f", c.globalFile, "-f", c.teamFn, "--dry-run")
			assert.Contains(t, dryRunOutput, "[!] would've set org_settings.gitops to defaults because not defined in YAML: gitops_mode_enabled, repository_url")
			assert.Contains(t, dryRunOutput, "[!] would've set org_settings.server_settings to defaults because not defined in YAML: ai_features_disabled")
			assert.Contains(t, dryRunOutput, "report_cap")
			assert.Regexp(t, `\[!\] would've set org_settings\.smtp_settings to defaults because not defined in YAML: .*password.*server`, dryRunOutput)
			ac, err := s.DS.AppConfig(ctx)
			require.NoError(t, err)
			require.True(t, ac.GitOpsConfig.GitopsModeEnabled, "dry run must not reset")

			output := run("-f", c.globalFile, "-f", c.teamFn)
			assert.Contains(t, output, "[!] set org_settings.gitops to defaults because not defined in YAML: gitops_mode_enabled, repository_url")
			assert.Contains(t, output, "[!] set org_settings.smtp_settings to defaults because not defined in YAML: ")
			assertDefaults()

			// Nothing left to reset, so nothing to warn about.
			assert.NotContains(t, run("-f", c.globalFile, "-f", c.teamFn), "to defaults because not defined in YAML")
		})
	}

	t.Run("blank smtp password keeps the stored one", func(t *testing.T) {
		setNonDefaults()
		ac, err := s.DS.AppConfig(ctx)
		require.NoError(t, err)
		ac.SMTPSettings.SMTPAuthenticationType = fleet.AuthTypeNameUserNamePassword
		require.NoError(t, s.DS.SaveAppConfig(ctx, ac))

		smtpFile := func(smtpSettings string) string {
			return s.writeConfigFile(t, `
agent_options:
controls:
org_settings:
  server_settings:
    server_url: $FLEET_URL
  org_info:
    org_name: Fleet
  secrets:
  smtp_settings:
    port: 2525
    user_name: u
    authentication_type: authtype_username_password
`+smtpSettings+`
policies:
reports:
`)
		}

		for i, password := range []string{"", "\n    password:", "\n    password: \"\""} {
			sender := fmt.Sprintf("sender%d@example.com", i)
			run("-f", smtpFile("    server: smtp.example.com\n    sender_address: "+sender+password), "-f", teamFile)
			ac, err := s.DS.AppConfig(ctx)
			require.NoError(t, err)
			assert.Equal(t, sender, ac.SMTPSettings.SMTPSenderAddress)
			assert.Equal(t, "p", ac.SMTPSettings.SMTPPassword)
			assert.Empty(t, ac.SMTPSettings.SMTPDomain)
		}

		// The stored password must not follow the settings to another server.
		const destinationChangeRejected = "smtp_settings.password must be provided when changing server, port, user_name, or authentication_type"
		for _, extraArgs := range [][]string{{"--dry-run"}, nil} {
			args := append([]string{"gitops", "--config", fleetctlConfig.Name(), "-f", smtpFile("    server: smtp2.example.com"), "-f", teamFile}, extraArgs...)
			_, err := fleetctltest.RunAppNoChecks(args)
			require.ErrorContains(t, err, destinationChangeRejected)
		}
		ac, err = s.DS.AppConfig(ctx)
		require.NoError(t, err)
		assert.Equal(t, "smtp.example.com", ac.SMTPSettings.SMTPServer)

		run("-f", smtpFile("    server: smtp2.example.com\n    password: p2"), "-f", teamFile)
		ac, err = s.DS.AppConfig(ctx)
		require.NoError(t, err)
		assert.Equal(t, "smtp2.example.com", ac.SMTPSettings.SMTPServer)
		assert.Equal(t, "p2", ac.SMTPSettings.SMTPPassword)
	})
}

func (s *enterpriseIntegrationGitopsTestSuite) TestDiskEncryptionProfileConflict() {
	t := s.T()
	ctx := t.Context()

	user := s.createGitOpsUser(t)
	fleetctlConfig := s.createFleetctlConfig(t, user)
	t.Setenv("FLEET_URL", s.Server.URL)

	dir := t.TempDir()
	fvPath := filepath.Join(dir, "fv.mobileconfig")
	require.NoError(t, os.WriteFile(fvPath, fmt.Appendf(nil, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array>
		<dict>
			<key>PayloadIdentifier</key>
			<string>com.example.fv.payload</string>
			<key>PayloadType</key>
			<string>%s</string>
			<key>PayloadUUID</key>
			<string>%s</string>
			<key>PayloadVersion</key>
			<integer>1</integer>
		</dict>
	</array>
	<key>PayloadDisplayName</key>
	<string>FV</string>
	<key>PayloadIdentifier</key>
	<string>com.example.fv</string>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>%s</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
</dict>
</plist>`, mobileconfig.FleetFileVaultPayloadType, uuid.NewString(), uuid.NewString()), 0o644))

	const teamTemplate = `
controls:
  apple_settings:
    enable_disk_encryption: %t
    configuration_profiles:
%s
software:
reports:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"%s"}]
`
	teamName := uuid.NewString()
	teamSecret := uuid.NewString()
	teamFile := filepath.Join(dir, "team.yml")
	writeTeam := func(encryption, withProfile bool) {
		var profiles string
		if withProfile {
			profiles = "      - path: " + fvPath
		}
		require.NoError(t, os.WriteFile(teamFile, fmt.Appendf(nil, teamTemplate, encryption, profiles, teamName, teamSecret), 0o644))
	}
	gitops := func(dryRun bool) error {
		args := []string{"gitops", "--config", fleetctlConfig.Name(), "-f", teamFile}
		if dryRun {
			args = append(args, "--dry-run")
		}
		_, err := fleetctltest.RunAppNoChecks(args)
		return err
	}
	state := func() (encryption bool, profiles int) {
		team, err := s.DS.TeamByName(ctx, teamName)
		require.NoError(t, err)
		cfg, err := s.DS.TeamMDMConfig(ctx, team.ID)
		require.NoError(t, err)
		profs, _, err := s.DS.ListMDMConfigProfiles(ctx, &team.ID, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
		require.NoError(t, err)
		return cfg.DiskEncryptionConfig().MacOSEnabled, len(profs)
	}
	clientErr := `controls.apple_settings.configuration_profiles[]: "fv.mobileconfig": ` + fleet.DiskEncryptionAlreadyEnforcedErrorMessage

	// Enforcement with a conflicting profile fails in both runs, before anything is applied.
	writeTeam(true, true)
	require.ErrorContains(t, gitops(true), clientErr)
	require.ErrorContains(t, gitops(false), clientErr)
	_, err := s.DS.TeamByName(ctx, teamName)
	require.True(t, fleet.IsNotFound(err), "nothing must be applied")

	// The profile alone is fine.
	writeTeam(false, true)
	require.NoError(t, gitops(false))
	encryption, profiles := state()
	require.False(t, encryption)
	require.Equal(t, 1, profiles)

	// Removing the profile and turning on encryption in one run fails on the server: settings save first, while the
	// profile is still stored.
	writeTeam(true, false)
	require.ErrorContains(t, gitops(false), fleet.DiskEncryptionProfileExistsErrorMessage)
	encryption, profiles = state()
	require.False(t, encryption)
	require.Equal(t, 1, profiles)

	// Two runs work: remove the profile, then turn on encryption.
	writeTeam(false, false)
	require.NoError(t, gitops(false))
	writeTeam(true, false)
	require.NoError(t, gitops(false))
	encryption, profiles = state()
	require.True(t, encryption)
	require.Zero(t, profiles)

	// Turning off encryption and adding the profile: the dry run compares the new profile with the saved settings and
	// reports the conflict; the real run saves settings first and succeeds.
	writeTeam(false, true)
	require.ErrorContains(t, gitops(true), fleet.DiskEncryptionAlreadyEnforcedReason)
	require.NoError(t, gitops(false))
	encryption, profiles = state()
	require.False(t, encryption)
	require.Equal(t, 1, profiles)
}
