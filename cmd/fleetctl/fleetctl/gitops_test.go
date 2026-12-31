package fleetctl

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/cmd/fleetctl/fleetctl/testing_utils"
	"github.com/fleetdm/fleet/v4/pkg/file"
	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/pkg/removednames"
	"github.com/fleetdm/fleet/v4/pkg/spec"
	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/tokenpki"
	mdmtest "github.com/fleetdm/fleet/v4/server/mdm/testing_utils"
	mdmtesting "github.com/fleetdm/fleet/v4/server/mdm/testing_utils"
	"github.com/fleetdm/fleet/v4/server/mock"
	digicert_mock "github.com/fleetdm/fleet/v4/server/mock/digicert"
	mdmmock "github.com/fleetdm/fleet/v4/server/mock/mdm"
	scep_mock "github.com/fleetdm/fleet/v4/server/mock/scep"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/service"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v2"
)

const (
	teamName       = "Team Test"
	fleetServerURL = "https://fleet.example.com"
	orgName        = "GitOps Test"
)

// setupDefaultTeamConfigMocks sets up the mock functions for DefaultTeamConfig operations
// needed for No Team webhook settings in premium license tests
func setupDefaultTeamConfigMocks(ds interface{}) {
	switch d := ds.(type) {
	case *mock.DataStore:
		d.DefaultTeamConfigFunc = func(ctx context.Context) (*fleet.TeamConfig, error) {
			return &fleet.TeamConfig{}, nil
		}
		d.SaveDefaultTeamConfigFunc = func(ctx context.Context, config *fleet.TeamConfig) error {
			return nil
		}
		d.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, opts fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
			return []*fleet.CertificateTemplateResponseSummary{}, &fleet.PaginationMetadata{}, nil
		}
	case *mock.Store:
		// mock.Store embeds DataStore, so we can set the functions on the embedded struct
		d.DefaultTeamConfigFunc = func(ctx context.Context) (*fleet.TeamConfig, error) {
			return &fleet.TeamConfig{}, nil
		}
		d.SaveDefaultTeamConfigFunc = func(ctx context.Context, config *fleet.TeamConfig) error {
			return nil
		}
		d.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, opts fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
			return []*fleet.CertificateTemplateResponseSummary{}, &fleet.PaginationMetadata{}, nil
		}
	}
}

func TestGitOpsFilenameValidation(t *testing.T) {
	filename := strings.Repeat("a", filenameMaxLength+1)
	_, err := runAppNoChecks([]string{"gitops", "-f", filename})
	assert.ErrorContains(t, err, "file name must be less than")
}

func TestGitOpsBasicGlobalFree(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables

	_, ds := testing_utils.RunServerWithMockedDS(t)

	setupEmptyGitOpsMocks(ds)

	// Mock appConfig
	savedAppConfig := &fleet.AppConfig{}
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{}, nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
		savedAppConfig = config
		return nil
	}
	var enrolledSecrets []*fleet.EnrollSecret
	ds.ApplyEnrollSecretsFunc = func(ctx context.Context, teamID *uint, secrets []*fleet.EnrollSecret) error {
		enrolledSecrets = secrets
		return nil
	}

	// Mock DefaultTeamConfig functions for No Team webhook settings

	tmpFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)

	const (
		fleetServerURL = "https://fleet.example.com"
		orgName        = "GitOps Test"
	)
	t.Setenv("FLEET_SERVER_URL", fleetServerURL)

	_, err = tmpFile.WriteString(
		`
controls:
queries:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: $FLEET_SERVER_URL
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: ${ORG_NAME}
  secrets:
`,
	)
	require.NoError(t, err)

	// No file
	var errWriter strings.Builder
	_, err = runAppNoChecks([]string{"gitops", tmpFile.Name()})
	require.Error(t, err)
	assert.Equal(t, `Required flag "f" not set`, err.Error())

	// Blank file
	errWriter.Reset()
	_, err = runAppNoChecks([]string{"gitops", "-f", ""})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "file name cannot be empty")

	// Bad file
	errWriter.Reset()
	_, err = runAppNoChecks([]string{"gitops", "-f", "fileDoesNotExist.yml"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no such file or directory")

	// Empty file
	errWriter.Reset()
	badFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = runAppNoChecks([]string{"gitops", "-f", badFile.Name()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "add `org_settings:` as a top-level key")

	// DoGitOps error
	t.Setenv("ORG_NAME", "")
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "organization name must be present")

	// Missing controls is now allowed (controls is optional).
	tmpFile2, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = tmpFile2.WriteString(
		`
queries:
policies:
agent_options:
labels:
controls:
org_settings:
  server_settings:
    server_url: https://example.com
  org_info:
    contact_url: https://example.com/contact
    org_name: Foobar
  secrets:
`,
	)
	require.NoError(t, err)
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile2.Name()})
	require.NoError(t, err)
	savedAppConfig = &fleet.AppConfig{}

	// Dry run
	t.Setenv("ORG_NAME", orgName)
	_ = runAppForTest(t, []string{"gitops", "-f", tmpFile.Name(), "--dry-run"})
	assert.Equal(t, fleet.AppConfig{}, *savedAppConfig, "AppConfig should be empty")

	// Real run
	_ = runAppForTest(t, []string{"gitops", "-f", tmpFile.Name()})
	assert.Equal(t, orgName, savedAppConfig.OrgInfo.OrgName)
	assert.Equal(t, fleetServerURL, savedAppConfig.ServerSettings.ServerURL)
	assert.Empty(t, enrolledSecrets)
}

func TestGitOpsGlobalYaraRules(t *testing.T) {
	_, ds := testing_utils.RunServerWithMockedDS(t)

	setupEmptyGitOpsMocks(ds)

	var savedAppConfig *fleet.AppConfig
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{}, nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
		savedAppConfig = config
		return nil
	}
	ds.ApplyEnrollSecretsFunc = func(ctx context.Context, teamID *uint, secrets []*fleet.EnrollSecret) error {
		return nil
	}
	var appliedRules []fleet.YaraRule
	ds.ApplyYaraRulesFunc = func(ctx context.Context, rules []fleet.YaraRule) error {
		appliedRules = rules
		return nil
	}

	const ruleContents = "rule test { condition: true }"
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "rule1.yar"), []byte(ruleContents), 0o600))
	defaultFile := filepath.Join(dir, "default.yml")
	require.NoError(t, os.WriteFile(defaultFile, []byte(`
controls:
queries:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_name: GitOps Test
  secrets:
  yara_rules:
    - path: ./rule1.yar
`), 0o600))

	_ = runAppForTest(t, []string{"gitops", "-f", defaultFile, "--dry-run"})
	assert.Nil(t, savedAppConfig)

	_ = runAppForTest(t, []string{"gitops", "-f", defaultFile})
	want := []fleet.YaraRule{{Name: "rule1.yar", Contents: ruleContents}}
	require.NotNil(t, savedAppConfig)
	assert.Equal(t, want, savedAppConfig.YaraRules)
	assert.Equal(t, want, appliedRules)
}

func TestGitOpsGlobalGoogleWorkspaceRequiresPremium(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables.

	// Google Workspace IdP is premium-only. Applying it via GitOps on a free
	// license must be rejected end to end (YAML parse -> PATCH /config ->
	// ModifyAppConfig premium gate), and nothing must be persisted.
	_, ds := testing_utils.RunServerWithMockedDS(t)

	setupEmptyGitOpsMocks(ds)

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{}, nil
	}
	saveCalled := false
	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
		saveCalled = true
		return nil
	}
	ds.ApplyEnrollSecretsFunc = func(ctx context.Context, teamID *uint, secrets []*fleet.EnrollSecret) error {
		return nil
	}

	t.Setenv("FLEET_SERVER_URL", "https://fleet.example.com")

	tmpFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = tmpFile.WriteString(`
controls:
queries:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: $FLEET_SERVER_URL
  org_info:
    contact_url: https://example.com/contact
    org_name: GitOps GW Test
  integrations:
    google_workspace:
      - domain: example.com
        impersonated_user_email: admin@example.com
        api_key_json:
          client_email: sa@example.com
          private_key: FAKE_PRIVATE_KEY
  secrets:
`)
	require.NoError(t, err)

	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing or invalid license")
	assert.False(t, saveCalled, "config must not be saved when the premium gate rejects google_workspace")
}

func TestGitOpsGlobalGoogleWorkspaceCleared(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables.
	// GitOps is declarative: a Google Workspace integration that is absent, set to
	// empty, or has only empty fields must be cleared on the server. Clearing is
	// allowed on a free license (the premium gate only blocks *setting* it).
	existingGW := []*fleet.GoogleWorkspaceIntegration{{
		Domain:                "example.com",
		ImpersonatedUserEmail: "admin@example.com",
		ApiKey: fleet.GoogleCalendarApiKey{Values: map[string]string{
			fleet.GoogleCalendarEmail:      "sa@example.com",
			fleet.GoogleCalendarPrivateKey: "k",
		}},
	}}

	cases := []struct {
		name         string
		integrations string
	}{
		{"absent", "  integrations:"},
		{"empty list", "  integrations:\n    google_workspace: []"},
		{
			"all empty fields",
			"  integrations:\n    google_workspace:\n      - domain: \"\"\n        impersonated_user_email: \"\"\n        api_key_json: \"\"",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, ds := testing_utils.RunServerWithMockedDS(t)
			setupEmptyGitOpsMocks(ds)

			var savedAppConfig *fleet.AppConfig
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				cfg := &fleet.AppConfig{}
				cfg.Integrations.GoogleWorkspace = existingGW
				return cfg, nil
			}
			ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
				savedAppConfig = config
				return nil
			}
			ds.ApplyEnrollSecretsFunc = func(ctx context.Context, teamID *uint, secrets []*fleet.EnrollSecret) error {
				return nil
			}

			t.Setenv("FLEET_SERVER_URL", "https://fleet.example.com")

			tmpFile, err := os.CreateTemp(t.TempDir(), "*.yml")
			require.NoError(t, err)
			content := fmt.Sprintf(`
controls:
queries:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: $FLEET_SERVER_URL
  org_info:
    contact_url: https://example.com/contact
    org_name: GitOps GW Clear Test
%s
  secrets:
`, c.integrations)
			_, err = tmpFile.WriteString(content)
			require.NoError(t, err)

			_ = runAppForTest(t, []string{"gitops", "-f", tmpFile.Name()})

			require.NotNil(t, savedAppConfig)
			assert.Empty(t, savedAppConfig.Integrations.GoogleWorkspace, "google_workspace should be cleared")
		})
	}
}

func TestGitOpsGlobalGoogleConditionalAccessTurnedOff(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables.
	// An absent or null google_conditional_access turns the integration off.
	cases := []struct {
		name         string
		integrations string
	}{
		{"absent", "  integrations:"},
		{"null", "  integrations:\n    google_conditional_access:"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, ds := testing_utils.RunServerWithMockedDS(t)
			setupEmptyGitOpsMocks(ds)

			var savedAppConfig *fleet.AppConfig
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				cfg := &fleet.AppConfig{}
				cfg.Integrations.GoogleConditionalAccess = &fleet.GoogleConditionalAccessIntegration{
					CustomerID: "C02cajzvg", AdminEmail: "admin@example.com",
				}
				return cfg, nil
			}
			ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
				savedAppConfig = config
				return nil
			}
			ds.ApplyEnrollSecretsFunc = func(ctx context.Context, teamID *uint, secrets []*fleet.EnrollSecret) error {
				return nil
			}

			t.Setenv("FLEET_SERVER_URL", "https://fleet.example.com")

			tmpFile, err := os.CreateTemp(t.TempDir(), "*.yml")
			require.NoError(t, err)
			_, err = fmt.Fprintf(tmpFile, `
controls:
queries:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: $FLEET_SERVER_URL
  org_info:
    contact_url: https://example.com/contact
    org_name: GitOps GCA Test
%s
  secrets:
`, c.integrations)
			require.NoError(t, err)

			_ = runAppForTest(t, []string{"gitops", "-f", tmpFile.Name()})

			require.NotNil(t, savedAppConfig)
			require.Nil(t, savedAppConfig.Integrations.GoogleConditionalAccess)
		})
	}
}

func writeServiceNowGitOpsFile(t *testing.T, integrations string) string {
	tmpFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = fmt.Fprintf(tmpFile, `
controls:
queries:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: $FLEET_SERVER_URL
  org_info:
    contact_url: https://example.com/contact
    org_name: GitOps ServiceNow Test
%s
  secrets:
`, integrations)
	require.NoError(t, err)
	require.NoError(t, tmpFile.Close())
	return tmpFile.Name()
}

func TestGitOpsGlobalServiceNow(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables.
	const apiKey = "servicenow-api-key"
	var requests atomic.Int32
	instance := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Header.Get("x-sn-apikey") != apiKey:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"User is not authenticated","detail":"Required to provide Auth information"},"status":"failure"}`))
		case r.URL.Path == "/api/now/table/sys_choice":
			_, _ = w.Write([]byte(`{"result":[{"label":"Fleet"}]}`))
		case r.URL.Path == "/api/now/identifyreconcile/query":
			_, _ = w.Write([]byte(`{"result":{"items":[]}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(instance.Close)

	// The Fleet server's HTTP clients are built on http.DefaultTransport, so
	// that's where the test certificate has to be trusted.
	origTransport := http.DefaultTransport
	http.DefaultTransport = instance.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = origTransport })

	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(t, &service.TestServerOpts{
		License:       license,
		KeyValueStore: testing_utils.NewMemKeyValueStore(),
	})
	setupEmptyGitOpsMocks(ds)

	stored := &fleet.AppConfig{}
	storedKey := ""
	ds.ServiceNowAPIKeyFunc = func(ctx context.Context) (string, error) {
		if storedKey == "" {
			return "", &notFoundError{}
		}
		return storedKey, nil
	}
	ds.SaveServiceNowAPIKeyFunc = func(ctx context.Context, apiKey string) error {
		storedKey = apiKey
		return nil
	}
	ds.DeleteServiceNowIntegrationFunc = func(ctx context.Context) error {
		storedKey = ""
		return nil
	}
	saves := 0
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return stored.Copy(), nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
		saves++
		stored = config.Copy()
		return nil
	}
	ds.ApplyEnrollSecretsFunc = func(ctx context.Context, teamID *uint, secrets []*fleet.EnrollSecret) error {
		return nil
	}

	t.Setenv("FLEET_SERVER_URL", "https://fleet.example.com")
	t.Setenv("SERVICENOW_URL", instance.URL)
	t.Setenv("SERVICENOW_API_KEY", apiKey)
	connected := writeServiceNowGitOpsFile(t,
		"  integrations:\n    servicenow:\n      url: $SERVICENOW_URL\n      api_key: $SERVICENOW_API_KEY")

	_ = runAppForTest(t, []string{"gitops", "-f", connected, "--dry-run"})
	require.Zero(t, saves)
	require.Zero(t, requests.Load())

	_ = runAppForTest(t, []string{"gitops", "-f", connected})
	require.Equal(t, &fleet.ServiceNowIntegration{URL: instance.URL}, stored.Integrations.ServiceNow)
	require.Equal(t, apiKey, storedKey)
	require.EqualValues(t, 2, requests.Load())

	_ = runAppForTest(t, []string{"gitops", "-f", connected})
	require.Equal(t, &fleet.ServiceNowIntegration{URL: instance.URL}, stored.Integrations.ServiceNow)
	require.Equal(t, apiKey, storedKey)
	require.EqualValues(t, 2, requests.Load(), "an unchanged connection is not tested again")

	t.Setenv("SERVICENOW_API_KEY", "wrong-key")
	savesBefore := saves
	_, err := runAppNoChecks([]string{"gitops", "-f", connected})
	require.ErrorContains(t, err, "ServiceNow rejected the API key")
	require.Equal(t, savesBefore, saves)
	require.Equal(t, apiKey, storedKey)

	for _, integrations := range []string{"  integrations:\n    servicenow:", "  integrations:"} {
		stored.Integrations.ServiceNow, storedKey = &fleet.ServiceNowIntegration{URL: instance.URL}, apiKey
		_ = runAppForTest(t, []string{"gitops", "-f", writeServiceNowGitOpsFile(t, integrations)})
		require.Nil(t, stored.Integrations.ServiceNow, integrations)
		require.Empty(t, storedKey, integrations)
	}
}

func TestGitOpsGlobalServiceNowRequiresPremium(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables.
	_, ds := testing_utils.RunServerWithMockedDS(t)
	setupEmptyGitOpsMocks(ds)

	stored := &fleet.AppConfig{}
	saveCalled := false
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return stored.Copy(), nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
		saveCalled = true
		stored = config.Copy()
		return nil
	}
	ds.ApplyEnrollSecretsFunc = func(ctx context.Context, teamID *uint, secrets []*fleet.EnrollSecret) error {
		return nil
	}

	t.Setenv("FLEET_SERVER_URL", "https://fleet.example.com")
	_, err := runAppNoChecks([]string{"gitops", "-f", writeServiceNowGitOpsFile(t,
		"  integrations:\n    servicenow:\n      url: https://example.service-now.com\n      api_key: key")})
	require.ErrorContains(t, err, "missing or invalid license")
	require.False(t, saveCalled)

	// Left over from before a license downgrade.
	stored.Integrations.ServiceNow = &fleet.ServiceNowIntegration{URL: "https://example.service-now.com"}
	ds.DeleteServiceNowIntegrationFunc = func(ctx context.Context) error { return nil }
	_ = runAppForTest(t, []string{"gitops", "-f", writeServiceNowGitOpsFile(t, "  integrations:")})
	require.Nil(t, stored.Integrations.ServiceNow)
	require.True(t, ds.DeleteServiceNowIntegrationFuncInvoked)
}

func TestGitOpsQueryLabelsIncludeAnyRequiresPremium(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables

	_, ds := testing_utils.RunServerWithMockedDS(t)

	setupEmptyGitOpsMocks(ds)
	// Return no existing labels so the label referenced by the query is treated as new (Op "+")
	// and passes label-existence validation before reaching the premium check.

	tmpFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = tmpFile.WriteString(`
controls:
policies:
agent_options:
labels:
  - name: some-label
    description: A test label
    label_membership_type: dynamic
    query: SELECT 1
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: GitOps Test
  secrets:
queries:
  - name: test-query
    description: a test query
    query: SELECT 1
    labels_include_any:
      - some-label
`)
	require.NoError(t, err)

	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name()})
	require.Error(t, err)
	assert.ErrorContains(t, err, "labels_include_any")
	assert.ErrorContains(t, err, "Fleet Premium")
}

func TestGitOpsDryRunRejectsInvalidLabelPlatform(t *testing.T) {
	_, ds := testing_utils.RunServerWithMockedDS(t)
	setupEmptyGitOpsMocks(ds)

	tmpFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = tmpFile.WriteString(`
controls:
policies:
agent_options:
queries:
labels:
  - name: Test - bados invalid platform
    query: SELECT 1;
    platform: bados
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_name: GitOps Test
  secrets:
`)
	require.NoError(t, err)

	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name(), "--dry-run"})
	require.ErrorContains(t, err, "invalid platform")
	require.ErrorContains(t, err, "bados")
}

func TestGitOpsBasicGlobalPremium(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables

	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	scepConfig := &scep_mock.SCEPConfigService{}
	scepConfig.ValidateSCEPURLFunc = func(_ context.Context, _ string) error { return nil }
	scepConfig.ValidateNDESSCEPAdminURLFunc = func(_ context.Context, _ fleet.NDESSCEPProxyCA) error { return nil }
	digiCertService := &digicert_mock.Service{}
	digiCertService.VerifyProfileIDFunc = func(_ context.Context, _ fleet.DigiCertCA) error { return nil }
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:           license,
			KeyValueStore:     testing_utils.NewMemKeyValueStore(),
			EnableSCEPProxy:   true,
			SCEPConfigService: scepConfig,
			DigiCertService:   digiCertService,
		},
	)

	// Mock Apple GDMF API (required for validating OS update minimum version settings)
	mdmtest.StartNewAppleGDMFTestServer(t)

	setupEmptyGitOpsMocks(ds)

	// Mock DefaultTeamConfig functions for No Team webhook settings

	// Mock appConfig
	savedAppConfig := &fleet.AppConfig{}
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			// Set a GitOps UI mode to verify that applying GitOps config won't overwrite it.
			GitOpsConfig: fleet.GitOpsConfig{
				GitopsModeEnabled: true,
				RepositoryURL:     "https://didsomeonesaygitops.biz",
				Exceptions: fleet.GitOpsExceptions{
					Labels:   false,
					Software: true,
					Secrets:  false,
				},
			},
		}, nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
		savedAppConfig = config
		return nil
	}

	var enrolledSecrets []*fleet.EnrollSecret
	ds.ApplyEnrollSecretsFunc = func(ctx context.Context, teamID *uint, secrets []*fleet.EnrollSecret) error {
		enrolledSecrets = secrets
		return nil
	}
	ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
		return map[string]uint{names[0]: 1}, nil
	}

	// we'll use to mock datastore persistence
	var storedCAs fleet.GroupedCertificateAuthorities
	muStoredCAs := sync.Mutex{}

	ds.BatchApplyCertificateAuthoritiesFunc = func(ctx context.Context, ops fleet.CertificateAuthoritiesBatchOperations) ([]uint, error) {
		muStoredCAs.Lock()
		defer muStoredCAs.Unlock()
		if len(ops.Delete) > 0 {
			storedCAs = fleet.GroupedCertificateAuthorities{}
		}
		upserts := make([]*fleet.CertificateAuthority, 0, len(ops.Add)+len(ops.Update))
		upserts = append(upserts, ops.Add...)
		upserts = append(upserts, ops.Update...)
		if len(upserts) > 0 {
			g, err := fleet.GroupCertificateAuthoritiesByType(upserts)
			if err != nil {
				return nil, err
			}
			// Merge into stored state per CA type, like a real DB upsert.
			if g.NDESSCEP != nil {
				storedCAs.NDESSCEP = g.NDESSCEP
			}
			if len(g.DigiCert) > 0 {
				storedCAs.DigiCert = g.DigiCert
			}
			if len(g.CustomScepProxy) > 0 {
				storedCAs.CustomScepProxy = g.CustomScepProxy
			}
			if len(g.Hydrant) > 0 {
				storedCAs.Hydrant = g.Hydrant
			}
			if len(g.GoogleCAS) > 0 {
				storedCAs.GoogleCAS = g.GoogleCAS
			}
		}
		return nil, nil
	}

	ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
		require.True(t, includeSecrets) // for gitops flows we expect all calls to include secrets

		muStoredCAs.Lock()
		defer muStoredCAs.Unlock()
		return &storedCAs, nil
	}
	ds.HasAppleUpdateConfigProfileConfiguredFunc = func(ctx context.Context, teamID uint) (bool, error) {
		return false, nil
	}

	tmpFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)

	const (
		fleetServerURL = "https://fleet.example.com"
		orgName        = "GitOps Premium Test"
	)
	t.Setenv("FLEET_SERVER_URL", fleetServerURL)

	_, err = tmpFile.WriteString(
		`
controls:
  macos_updates:
    deadline: "2024-03-03"
    minimum_version: "14.6.1"
  ios_updates:
    deadline: "2022-02-02"
    minimum_version: "17.6"
    update_new_hosts: true
  ipados_updates:
    deadline: "2023-03-03"
    minimum_version: "17.6"
    update_new_hosts: false
  enable_disk_encryption: true
  windows_require_bitlocker_pin: true
queries:
policies:
labels:
agent_options:
org_settings:
  certificate_authorities:
    ndes_scep_proxy:
      url: https://ndes.example.com/scep
      admin_url: https://ndes.example.com/admin
      username: ndes_user
      password: ndes_password
    digicert:
      - name: DigiCert
        url: https://one.digicert.com
        api_token: digicert_api_token
        profile_id: digicert_profile_id
        certificate_common_name: digicert_cn
        certificate_user_principal_names: ["digicert_upn"]
        certificate_seat_id: digicert_seat_id
      - name: DigiCert2
        url: https://two.digicert.com
        api_token: digicert_api_token2
        profile_id: digicert_profile_id2
        certificate_common_name: digicert_cn2
        certificate_seat_id: digicert_seat_id2
    custom_scep_proxy:
      - name: CustomScepProxy
        url: https://custom.scep.proxy.com
        challenge: challenge
      - name: CustomScepProxy2
        url: https://custom.scep.proxy.com2
        challenge: challenge2
  server_settings:
    server_url: $FLEET_SERVER_URL
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: ${ORG_NAME}
  secrets:
software:
`,
	)
	require.NoError(t, err)

	// Dry run
	t.Setenv("ORG_NAME", orgName)
	_ = runAppForTest(t, []string{"gitops", "-f", tmpFile.Name(), "--dry-run"})
	assert.Equal(t, fleet.AppConfig{}, *savedAppConfig, "AppConfig should be empty")

	// Dry run will get existing CAs but won't apply anything
	assert.True(t, ds.GetGroupedCertificateAuthoritiesFuncInvoked)
	ds.GetGroupedCertificateAuthoritiesFuncInvoked = false
	assert.False(t, ds.BatchApplyCertificateAuthoritiesFuncInvoked)

	// Real run
	_ = runAppForTest(t, []string{"gitops", "-f", tmpFile.Name()})
	assert.Equal(t, orgName, savedAppConfig.OrgInfo.OrgName)
	assert.Equal(t, fleetServerURL, savedAppConfig.ServerSettings.ServerURL)
	assert.Empty(t, enrolledSecrets)

	// GitOps mode is reset because the YAML omits it; the exceptions are UI-only and survive.
	assert.False(t, savedAppConfig.GitOpsConfig.GitopsModeEnabled)
	assert.Empty(t, savedAppConfig.GitOpsConfig.RepositoryURL)
	assert.Equal(t, savedAppConfig.GitOpsConfig.Exceptions.Labels, false)
	assert.Equal(t, savedAppConfig.GitOpsConfig.Exceptions.Software, true)
	assert.Equal(t, savedAppConfig.GitOpsConfig.Exceptions.Secrets, false)

	// Check MDM settings
	require.True(t, savedAppConfig.MDM.EnableDiskEncryption.Value)
	require.True(t, savedAppConfig.MDM.RequireBitLockerPIN.Value)
	require.Equal(t, "14.6.1", savedAppConfig.MDM.MacOSUpdates.MinimumVersion.Value)
	require.Equal(t, "2024-03-03", savedAppConfig.MDM.MacOSUpdates.Deadline.Value)
	// To keep things backwards compatible if MinimumVersion & Deadline are set, then UpdateNewHosts should be set to true
	require.Equal(t, optjson.SetBool(true), savedAppConfig.MDM.MacOSUpdates.UpdateNewHosts)
	require.Equal(t, "2022-02-02", savedAppConfig.MDM.IOSUpdates.Deadline.Value)
	require.Equal(t, "17.6", savedAppConfig.MDM.IOSUpdates.MinimumVersion.Value)
	require.Equal(t, optjson.Bool{}, savedAppConfig.MDM.IOSUpdates.UpdateNewHosts)
	require.Equal(t, "2023-03-03", savedAppConfig.MDM.IPadOSUpdates.Deadline.Value)
	require.Equal(t, "17.6", savedAppConfig.MDM.IPadOSUpdates.MinimumVersion.Value)
	require.Equal(t, optjson.Bool{}, savedAppConfig.MDM.IPadOSUpdates.UpdateNewHosts)

	// Check certificate authorities
	assert.True(t, ds.GetGroupedCertificateAuthoritiesFuncInvoked)
	assert.True(t, ds.BatchApplyCertificateAuthoritiesFuncInvoked)
	muStoredCAs.Lock()
	defer muStoredCAs.Unlock()

	// check ndes
	require.NotNil(t, storedCAs.NDESSCEP)
	assert.Equal(t, "https://ndes.example.com/scep", storedCAs.NDESSCEP.URL)

	// check digicert
	assert.True(t, digiCertService.VerifyProfileIDFuncInvoked)
	assert.Len(t, storedCAs.DigiCert, 2)
	digicertByName := make(map[string]fleet.DigiCertCA, 2)
	for _, d := range storedCAs.DigiCert {
		digicertByName[d.Name] = d
	}
	d1, ok := digicertByName["DigiCert"]
	assert.True(t, ok)
	assert.Equal(t, "DigiCert", d1.Name)
	assert.Equal(t, "https://one.digicert.com", d1.URL)
	assert.Equal(t, "digicert_api_token", d1.APIToken)
	assert.Equal(t, "digicert_profile_id", d1.ProfileID)
	assert.Equal(t, "digicert_cn", d1.CertificateCommonName)
	assert.Equal(t, []string{"digicert_upn"}, d1.CertificateUserPrincipalNames)
	assert.Equal(t, "digicert_seat_id", d1.CertificateSeatID)
	d2, ok := digicertByName["DigiCert2"]
	assert.True(t, ok)
	assert.Equal(t, "DigiCert2", d2.Name)
	assert.Equal(t, "https://two.digicert.com", d2.URL)
	assert.Equal(t, "digicert_api_token2", d2.APIToken)
	assert.Equal(t, "digicert_profile_id2", d2.ProfileID)
	assert.Equal(t, "digicert_cn2", d2.CertificateCommonName)
	assert.Empty(t, d2.CertificateUserPrincipalNames)
	assert.Equal(t, "digicert_seat_id2", d2.CertificateSeatID)

	// check custom SCEP proxies
	assert.Len(t, storedCAs.CustomScepProxy, 2)
	customSCEPByName := make(map[string]fleet.CustomSCEPProxyCA, 2)
	for _, scep := range storedCAs.CustomScepProxy {
		customSCEPByName[scep.Name] = scep
	}
	cs1, ok := customSCEPByName["CustomScepProxy"]
	assert.True(t, ok)
	assert.Equal(t, "CustomScepProxy", cs1.Name)
	assert.Equal(t, "https://custom.scep.proxy.com", cs1.URL)
	assert.Equal(t, "challenge", cs1.Challenge)
	cs2, ok := customSCEPByName["CustomScepProxy2"]
	assert.True(t, ok)
	assert.Equal(t, "CustomScepProxy2", cs2.Name)
	assert.Equal(t, "https://custom.scep.proxy.com2", cs2.URL)
	assert.Equal(t, "challenge2", cs2.Challenge)

	// // TODO(hca): if/when we have mock hydrant service, add yaml below to tmpFile and include
	// // following tests
	// // ```yaml
	// // hydrant:
	// //   - name: Hydrant
	// //     url: https://hydrant.example.com
	// //     client_id: hydrant_id
	// //     client_secret: hydrant_secret
	// //   - name: Hydrant2
	// //     url: https://hydrant2.example.com
	// //     client_id: hydrant2_id
	// //     client_secret: hydrant2_secret
	// // ````

	// // check hydrant
	// assert.Len(t, storedCAs.Hydrant, 2)
	// hydrantByName := make(map[string]fleet.HydrantCA, 2)
	// for _, h := range storedCAs.Hydrant {
	// 	hydrantByName[h.Name] = h
	// }
	// h1, ok := hydrantByName["Hydrant"]
	// assert.True(t, ok)
	// assert.Equal(t, "Hydrant", h1.Name)
	// assert.Equal(t, "https://hydrant.example.com", h1.URL)
	// assert.Equal(t, "hydrant_id", h1.ClientID)
	// assert.Equal(t, "hydrant_secret", h1.ClientSecret)
	// h2, ok := hydrantByName["Hydrant2"]
	// assert.True(t, ok)
	// assert.Equal(t, "Hydrant2", h2.Name)
	// assert.Equal(t, "https://hydrant2.example.com", h2.URL)
	// assert.Equal(t, "hydrant2_id", h2.ClientID)
	// assert.Equal(t, "hydrant2_secret", h2.ClientSecret)
}

func TestGitOpsMacOSUpdateNewHostsDefault(t *testing.T) {
	cases := []struct {
		name                          string
		currentlyStoredUpdateNewHosts optjson.Bool
		macOSUpdatesYAML              string
		wantUpdateNewHosts            optjson.Bool
	}{
		{
			name:                          "empty minimum_version and deadline default update_new_hosts to false",
			currentlyStoredUpdateNewHosts: optjson.SetBool(true),
			macOSUpdatesYAML: `
  macos_updates:
    deadline: ""
    minimum_version: ""`,
			wantUpdateNewHosts: optjson.SetBool(false),
		},
		{
			name:                          "configured minimum_version and deadline default update_new_hosts to true",
			currentlyStoredUpdateNewHosts: optjson.SetBool(false),
			macOSUpdatesYAML: `
  macos_updates:
    deadline: "2024-03-03"
    minimum_version: "14.6.1"`,
			wantUpdateNewHosts: optjson.SetBool(true),
		},
		{
			// "Update all new hosts to latest" with no minimum version is a valid config, so an
			// explicit update_new_hosts: true must be honored even when version/deadline are empty.
			name:                          "explicit update_new_hosts true is honored without minimum_version or deadline",
			currentlyStoredUpdateNewHosts: optjson.SetBool(false),
			macOSUpdatesYAML: `
  macos_updates:
    deadline: ""
    minimum_version: ""
    update_new_hosts: true`,
			wantUpdateNewHosts: optjson.SetBool(true),
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
			_, ds := testing_utils.RunServerWithMockedDS(t, &service.TestServerOpts{
				License:       license,
				KeyValueStore: testing_utils.NewMemKeyValueStore(),
			})

			// Mock Apple GDMF API (required for validating OS update minimum version settings).
			mdmtest.StartNewAppleGDMFTestServer(t)

			setupEmptyGitOpsMocks(ds)

			storedUpdateNewHosts := c.currentlyStoredUpdateNewHosts
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				cfg := &fleet.AppConfig{}
				cfg.MDM.MacOSUpdates.UpdateNewHosts = storedUpdateNewHosts
				return cfg, nil
			}
			savedAppConfig := &fleet.AppConfig{}
			ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
				savedAppConfig = config
				return nil
			}
			ds.HasAppleUpdateConfigProfileConfiguredFunc = func(ctx context.Context, teamID uint) (bool, error) {
				return false, nil
			}

			t.Setenv("FLEET_SERVER_URL", "https://fleet.example.com")

			tmpFile, err := os.CreateTemp(t.TempDir(), "*.yml")
			require.NoError(t, err)
			_, err = tmpFile.WriteString(`
controls:` + c.macOSUpdatesYAML + `
queries:
policies:
labels:
agent_options:
org_settings:
  server_settings:
    server_url: $FLEET_SERVER_URL
  org_info:
    contact_url: https://example.com/contact
    org_name: GitOps Test
  secrets:
software:
`)
			require.NoError(t, err)

			_ = runAppForTest(t, []string{"gitops", "-f", tmpFile.Name()})
			require.Equal(t, c.wantUpdateNewHosts, savedAppConfig.MDM.MacOSUpdates.UpdateNewHosts)
		})
	}
}

// TestGitOpsWindowsEntraIDs verifies that Windows Entra tenant and application client IDs round-trip through a
// `fleetctl gitops` apply (issue #46388). The client IDs include an upper-case GUID and a case-only duplicate of it,
// which exercises server-side normalization: client IDs are authorized case-insensitively, so they are stored
// canonically (lower-cased and de-duplicated) to avoid functionally-identical entries that differ only in case.
// SetupFullGitOpsPremiumServer configures the WSTEP cert/key so Windows MDM can be enabled, which the Entra ID
// settings require.
func TestGitOpsWindowsEntraIDs(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables.
	ds, savedAppConfigPtr, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

	const (
		fleetServerURL = "https://fleet.example.com"
		orgName        = "Fleet GitOps Entra Test"
	)
	t.Setenv("FLEET_SERVER_URL", fleetServerURL)

	writeGlobalFile := func(extraControls string) string {
		f, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = f.WriteString(fmt.Sprintf(`
controls:
%s
  windows_mdm_enabled: true
  android_enabled_and_configured: true
  windows_entra_tenant_ids:
    - 1a86b496-e2a4-43ef-ba00-20004e29b13b
  windows_entra_client_ids:
    - ABCDEF12-3456-7890-ABCD-EF1234567890
    - abcdef12-3456-7890-abcd-ef1234567890
    - 11111111-2222-3333-4444-555555555555
queries:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: %s
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: %s
  secrets:
    - secret: globalSecret
software:
`, extraControls, fleetServerURL, orgName))
		require.NoError(t, err)
		require.NoError(t, f.Close())
		return f.Name()
	}

	// include the Windows managed local account toggle in the applied controls
	globalFile := writeGlobalFile(`  setup_experience:
    windows_managed_local_account_enabled: true`)

	_ = runAppForTest(t, []string{"gitops", "-f", globalFile})

	require.True(t, ds.SaveAppConfigFuncInvoked)
	require.Equal(t, []string{"1a86b496-e2a4-43ef-ba00-20004e29b13b"}, (*savedAppConfigPtr).MDM.WindowsEntraTenantIDs.Value)
	// The upper-case client ID and its case-only duplicate are normalized to a single canonical lower-case entry.
	require.Equal(t,
		[]string{"abcdef12-3456-7890-abcd-ef1234567890", "11111111-2222-3333-4444-555555555555"},
		(*savedAppConfigPtr).MDM.WindowsEntraClientIDs.Value)
	require.True(t, (*savedAppConfigPtr).MDM.MacOSSetup.EnableManagedLocalAccountWindows.Value)

	// gitops is declarative for the managed local account toggle: re-applying without the key disables it
	_ = runAppForTest(t, []string{"gitops", "-f", writeGlobalFile("")})
	require.False(t, (*savedAppConfigPtr).MDM.MacOSSetup.EnableManagedLocalAccountWindows.Value)
}

// Disk encryption and key escrow moved from the flat controls.enable_disk_encryption
// and controls.windows_require_bitlocker_pin keys to per-platform ones under
// apple_settings / windows_settings / linux_settings.
// A file may not carry a flat key and its per-platform equivalent at once.
func TestGitOpsDiskEncryptionPerPlatform(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables.
	const (
		fleetServerURL = "https://fleet.example.com"
		orgName        = "Fleet GitOps Disk Encryption Test"
	)

	writeGlobalFile := func(t *testing.T, controls string) string {
		t.Helper()
		f, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = f.WriteString(fmt.Sprintf(`
controls:
%s
queries:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: %s
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: %s
  secrets:
    - secret: globalSecret
software:
`, controls, fleetServerURL, orgName))
		require.NoError(t, err)
		require.NoError(t, f.Close())
		return f.Name()
	}

	t.Run("rejects a flat key alongside its per-platform equivalent", func(t *testing.T) {
		for _, c := range []struct {
			name     string
			controls string
			wantErr  string
		}{
			{
				name: "apple enable",
				controls: `  enable_disk_encryption: true
  apple_settings:
    enable_disk_encryption: true`,
				wantErr: "controls.apple_settings.enable_disk_encryption and controls.enable_disk_encryption cannot both be set",
			},
			{
				name: "apple escrow",
				controls: `  enable_disk_encryption: true
  apple_settings:
    enable_escrow_disk_encryption_key: true`,
				wantErr: "controls.apple_settings.enable_escrow_disk_encryption_key and controls.enable_disk_encryption cannot both be set",
			},
			{
				name: "windows enable",
				controls: `  enable_disk_encryption: true
  windows_settings:
    enable_disk_encryption: true`,
				wantErr: "controls.windows_settings.enable_disk_encryption and controls.enable_disk_encryption cannot both be set",
			},
			{
				name: "linux escrow",
				controls: `  enable_disk_encryption: true
  linux_settings:
    enable_escrow_disk_encryption_key: true`,
				wantErr: "controls.linux_settings.enable_escrow_disk_encryption_key and controls.enable_disk_encryption cannot both be set",
			},
			{
				name: "bitlocker pin",
				controls: `  windows_require_bitlocker_pin: true
  windows_settings:
    enable_disk_encryption: true
    require_bitlocker_pin: true`,
				wantErr: "controls.windows_settings.require_bitlocker_pin and controls.windows_require_bitlocker_pin cannot both be set",
			},
		} {
			t.Run(c.name, func(t *testing.T) {
				testing_utils.SetupFullGitOpsPremiumServer(t)
				t.Setenv("FLEET_SERVER_URL", fleetServerURL)

				_, err := runAppNoChecks([]string{"gitops", "-f", writeGlobalFile(t, c.controls)})
				require.ErrorContains(t, err, c.wantErr)
			})
		}
	})

	// The PIN cannot be required without Windows disk encryption, whichever
	// spelling the file uses to turn encryption on.
	t.Run("rejects a BitLocker PIN without Windows disk encryption", func(t *testing.T) {
		for _, c := range []struct {
			name     string
			controls string
		}{
			{
				name: "per-platform encryption off",
				controls: `  windows_settings:
    enable_disk_encryption: false
    require_bitlocker_pin: true`,
			},
			{
				name: "per-platform encryption absent",
				controls: `  windows_settings:
    require_bitlocker_pin: true`,
			},
			{
				name: "flat encryption off",
				controls: `  enable_disk_encryption: false
  windows_settings:
    require_bitlocker_pin: true`,
			},
			{
				name: "flat encryption off with flat pin",
				controls: `  enable_disk_encryption: false
  windows_require_bitlocker_pin: true`,
			},
		} {
			t.Run(c.name, func(t *testing.T) {
				testing_utils.SetupFullGitOpsPremiumServer(t)
				t.Setenv("FLEET_SERVER_URL", fleetServerURL)

				_, err := runAppNoChecks([]string{"gitops", "-f", writeGlobalFile(t, c.controls)})
				require.ErrorContains(t, err, "controls.windows_settings.enable_disk_encryption must be true if controls.windows_settings.require_bitlocker_pin is true")
			})
		}
	})

	t.Run("applies the per-platform keys", func(t *testing.T) {
		_, savedAppConfigPtr, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
		t.Setenv("FLEET_SERVER_URL", fleetServerURL)

		_ = runAppForTest(t, []string{"gitops", "-f", writeGlobalFile(t, `  apple_settings:
    enable_disk_encryption: true
    enable_escrow_disk_encryption_key: false
  windows_settings:
    enable_disk_encryption: true
    require_bitlocker_pin: true
  linux_settings:
    enable_escrow_disk_encryption_key: true`)})

		mdm := (*savedAppConfigPtr).MDM
		require.True(t, mdm.MacOSSettings.EnableDiskEncryption.Value)
		require.False(t, mdm.MacOSSettings.EnableEscrowDiskEncryptionKey.Value)
		require.True(t, mdm.WindowsSettings.EnableDiskEncryption.Value)
		require.True(t, mdm.WindowsSettings.RequireBitLockerPIN.Value)
		require.True(t, mdm.LinuxSettings.EnableEscrowDiskEncryptionKey.Value)
		// The flat key is virtual: the AND of the four settings.
		require.False(t, mdm.EnableDiskEncryption.Value)
	})

	// The deprecated flat key on its own still has to fan out to every platform.
	t.Run("applies the deprecated flat key", func(t *testing.T) {
		_, savedAppConfigPtr, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
		t.Setenv("FLEET_SERVER_URL", fleetServerURL)

		_ = runAppForTest(t, []string{"gitops", "-f", writeGlobalFile(t, "  enable_disk_encryption: true")})

		mdm := (*savedAppConfigPtr).MDM
		require.True(t, mdm.MacOSSettings.EnableDiskEncryption.Value)
		require.True(t, mdm.MacOSSettings.EnableEscrowDiskEncryptionKey.Value)
		require.True(t, mdm.WindowsSettings.EnableDiskEncryption.Value)
		require.True(t, mdm.LinuxSettings.EnableEscrowDiskEncryptionKey.Value)
		require.True(t, mdm.EnableDiskEncryption.Value)
	})

	// A controls block carrying none of these keys used to panic on the
	// apple_settings type assertion.
	// GitOps is declarative: settings the file omits are turned off rather than
	// left at their stored values.
	t.Run("clears the settings the file omits", func(t *testing.T) {
		_, savedAppConfigPtr, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
		t.Setenv("FLEET_SERVER_URL", fleetServerURL)

		mdm := &(*savedAppConfigPtr).MDM
		mdm.EnableDiskEncryption = optjson.SetBool(true)
		mdm.MacOSSettings.EnableDiskEncryption = optjson.SetBool(true)
		mdm.MacOSSettings.EnableEscrowDiskEncryptionKey = optjson.SetBool(true)
		mdm.WindowsSettings.EnableDiskEncryption = optjson.SetBool(true)
		mdm.WindowsSettings.RequireBitLockerPIN = optjson.SetBool(true)
		mdm.RequireBitLockerPIN = optjson.SetBool(true)
		mdm.LinuxSettings.EnableEscrowDiskEncryptionKey = optjson.SetBool(true)

		_ = runAppForTest(t, []string{"gitops", "-f", writeGlobalFile(t, "  windows_mdm_enabled: true")})

		mdm = &(*savedAppConfigPtr).MDM
		require.False(t, mdm.MacOSSettings.EnableDiskEncryption.Value)
		require.False(t, mdm.MacOSSettings.EnableEscrowDiskEncryptionKey.Value)
		require.False(t, mdm.WindowsSettings.EnableDiskEncryption.Value)
		require.False(t, mdm.WindowsSettings.RequireBitLockerPIN.Value)
		require.False(t, mdm.RequireBitLockerPIN.Value)
		require.False(t, mdm.LinuxSettings.EnableEscrowDiskEncryptionKey.Value)
		require.False(t, mdm.EnableDiskEncryption.Value)
	})

	t.Run("accepts a controls block with no disk encryption keys", func(t *testing.T) {
		testing_utils.SetupFullGitOpsPremiumServer(t)
		t.Setenv("FLEET_SERVER_URL", fleetServerURL)

		_, err := runAppNoChecks([]string{"gitops", "-f", writeGlobalFile(t, "  windows_mdm_enabled: true")})
		require.NoError(t, err)
	})
}

func TestGitOpsExceptionEnforcement(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:       license,
			KeyValueStore: testing_utils.NewMemKeyValueStore(),
		},
	)

	setupEmptyGitOpsMocks(ds)

	// Test: excepted keys present in YAML → error
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			ServerSettings: fleet.ServerSettings{ServerURL: "https://fleet.example.com"},
			GitOpsConfig: fleet.GitOpsConfig{
				GitopsModeEnabled: true,
				RepositoryURL:     "https://example.com/repo",
				Exceptions:        fleet.GitOpsExceptions{Labels: true, Secrets: true, Software: true},
			},
		}, nil
	}

	// Labels excepted + present → error
	tmpFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = tmpFile.WriteString(`
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    org_name: Test
labels:
  - name: test-label
    query: SELECT 1
controls:
policies:
agent_options:
`)
	require.NoError(t, err)
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"labels" is excepted from GitOps management`)
	assert.Contains(t, err.Error(), `https://fleet.example.com/settings/integrations/change-management`)

	// Same, with a fleet that has a label of that name: the exception error still comes first, not a name conflict.
	ds.ListTeamsFunc = func(ctx context.Context, filter fleet.TeamFilter, opt fleet.ListOptions) ([]*fleet.Team, error) {
		return []*fleet.Team{{ID: 1, Name: "team1"}}, nil
	}
	ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
		if filter.TeamID != nil && *filter.TeamID == 1 {
			return []*fleet.LabelSpec{{ID: 1, Name: "test-label", Query: "SELECT 1"}}, nil
		}
		return nil, nil
	}
	fleetFile := filepath.Join(t.TempDir(), "team1.yml")
	require.NoError(t, os.WriteFile(fleetFile, []byte("name: team1\nagent_options:\ncontrols:\npolicies:\nreports:\n"), 0o600))
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name(), "-f", fleetFile})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"labels" is excepted from GitOps management`)
	assert.NotContains(t, err.Error(), fleet.LabelNameInUseByFleetsErrMsg)
	ds.ListTeamsFunc = func(ctx context.Context, filter fleet.TeamFilter, opt fleet.ListOptions) ([]*fleet.Team, error) {
		return nil, nil
	}
	ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
		return nil, nil
	}

	// Secrets excepted + present → error
	tmpFile2, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = tmpFile2.WriteString(`
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    org_name: Test
  secrets:
    - secret: mysecret
controls:
policies:
agent_options:
`)
	require.NoError(t, err)
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile2.Name()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"secrets" is excepted from GitOps management`)
	assert.Contains(t, err.Error(), `https://fleet.example.com/settings/integrations/change-management`)
	// Secrets excepted + present → error
	tmpFile3, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = tmpFile3.WriteString(`
name: test
controls:
policies:
agent_options:
software:
`)
	require.NoError(t, err)
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile3.Name()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"software" is excepted from GitOps management`)
	assert.Contains(t, err.Error(), `https://fleet.example.com/settings/integrations/change-management`)

	// Test: exceptions enforced even when GitOps mode is OFF (decoupled from UI mode)
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			GitOpsConfig: fleet.GitOpsConfig{
				GitopsModeEnabled: false,
				Exceptions:        fleet.GitOpsExceptions{Labels: true},
			},
		}, nil
	}
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"labels" is excepted from GitOps management`)
}

// TestGitOpsExceptionEnforcementFreeTier verifies that GitOps exception enforcement is
// skipped on free-tier instances, since free tier can't toggle the exception flags in
// the UI. A free-tier instance with stale exception flags set should not block applying
// a GitOps file that includes excepted keys.
func TestGitOpsExceptionEnforcementFreeTier(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables
	license := &fleet.LicenseInfo{Tier: fleet.TierFree}
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:       license,
			KeyValueStore: testing_utils.NewMemKeyValueStore(),
		},
	)

	setupEmptyGitOpsMocks(ds)

	// All exceptions set ON in the saved config — but the instance is free tier,
	// so these should be ignored and the gitops apply should succeed.
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			GitOpsConfig: fleet.GitOpsConfig{
				// UI gitops mode off — enabling it is premium-only, but the stored
				// Exceptions flags can still be non-zero from a prior premium state.
				GitopsModeEnabled: false,
				Exceptions:        fleet.GitOpsExceptions{Labels: true, Secrets: true, Software: true},
			},
		}, nil
	}

	// Labels excepted + present: should NOT error on free tier.
	tmpFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = tmpFile.WriteString(`
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    org_name: Test
labels:
  - name: test-label
    query: SELECT 1
controls:
policies:
agent_options:
`)
	require.NoError(t, err)
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name()})
	require.NoError(t, err)

	// Secrets excepted + present: should NOT error on free tier.
	tmpFile2, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = tmpFile2.WriteString(`
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    org_name: Test
  secrets:
    - secret: mysecret
controls:
policies:
agent_options:
`)
	require.NoError(t, err)
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile2.Name()})
	require.NoError(t, err)

	// Software excepted + present (team file): should NOT error on free tier.
	// (software exceptions only apply to team files.)
	tmpFile3, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = tmpFile3.WriteString(`
name: test
controls:
policies:
agent_options:
software:
`)
	require.NoError(t, err)
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile3.Name()})
	// Free tier may reject team files for other reasons, but it must NOT be the exception error.
	if err != nil {
		assert.NotContains(t, err.Error(), `"software" is excepted from GitOps management`)
	}
}

// TestGitOpsSecretsAppliedOnFreeTierDespiteException verifies that on free tier, secrets
// in a GitOps file are applied even when the server has GitOpsExceptions.Secrets=true
// (the default for new installs). Free-tier users can't toggle the exception off, so
// the exception flag must not cause secrets to be silently dropped.
func TestGitOpsSecretsAppliedOnFreeTierDespiteException(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables
	license := &fleet.LicenseInfo{Tier: fleet.TierFree}
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:       license,
			KeyValueStore: testing_utils.NewMemKeyValueStore(),
		},
	)
	setupEmptyGitOpsMocks(ds)

	// Server returns Exceptions.Secrets=true (the default for new installs).
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			GitOpsConfig: fleet.GitOpsConfig{
				Exceptions: fleet.GitOpsExceptions{Secrets: true},
			},
		}, nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error { return nil }

	var appliedSecrets []*fleet.EnrollSecret
	ds.ApplyEnrollSecretsFunc = func(ctx context.Context, teamID *uint, secrets []*fleet.EnrollSecret) error {
		appliedSecrets = secrets
		return nil
	}
	ds.IsEnrollSecretAvailableFunc = func(ctx context.Context, secret string, isNew bool, teamID *uint) (bool, error) {
		return true, nil
	}

	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(`
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    org_name: Test
  secrets:
    - secret: free-tier-secret-value
controls:
policies:
agent_options:
`)
	require.NoError(t, err)

	_, err = runAppNoChecks([]string{"gitops", "-f", globalFile.Name()})
	require.NoError(t, err)

	require.Len(t, appliedSecrets, 1, "secrets in YAML should be applied on free tier even when Exceptions.Secrets=true")
	assert.Equal(t, "free-tier-secret-value", appliedSecrets[0].Secret)
}

// TestGitOpsLabelsAppliedOnFreeTierDespiteException verifies that on free tier, labels
// in a GitOps file are applied even when the server has GitOpsExceptions.Labels=true
// (the value set by the exceptions migration for existing instances). Free-tier users
// can't toggle the exception off, so applying labels via GitOps must still work.
func TestGitOpsLabelsAppliedOnFreeTierDespiteException(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables
	license := &fleet.LicenseInfo{Tier: fleet.TierFree}
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:       license,
			KeyValueStore: testing_utils.NewMemKeyValueStore(),
		},
	)
	setupEmptyGitOpsMocks(ds)

	// Server returns Exceptions.Labels=true (the value set by the migration for existing instances).
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			GitOpsConfig: fleet.GitOpsConfig{
				Exceptions: fleet.GitOpsExceptions{Labels: true},
			},
		}, nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error { return nil }

	var appliedLabelSpecs []*fleet.LabelSpec
	ds.ApplyLabelSpecsWithAuthorFunc = func(ctx context.Context, specs []*fleet.LabelSpec, authorID *uint) error {
		appliedLabelSpecs = specs
		return nil
	}
	ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
		return nil, nil
	}

	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(`
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    org_name: Test
labels:
  - name: free-tier-label
    query: SELECT 1
controls:
policies:
agent_options:
`)
	require.NoError(t, err)

	_, err = runAppNoChecks([]string{"gitops", "-f", globalFile.Name()})
	require.NoError(t, err)

	require.Len(t, appliedLabelSpecs, 1, "labels in YAML should be applied on free tier even when Exceptions.Labels=true")
	assert.Equal(t, "free-tier-label", appliedLabelSpecs[0].Name)
}

// TestGitOpsExceptionsPreserveOmittedKeys verifies that when exceptions are ON,
// omitting the excepted keys from YAML preserves existing data.
func TestGitOpsExceptionsPreserveOmittedKeys(t *testing.T) {
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:       license,
			KeyValueStore: testing_utils.NewMemKeyValueStore(),
		},
	)
	setupEmptyGitOpsMocks(ds)

	// Tracking variables
	var appliedSecrets []*fleet.EnrollSecret
	var deletedLabels []string

	// --- Shared mocks ---
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			GitOpsConfig: fleet.GitOpsConfig{
				Exceptions: fleet.GitOpsExceptions{Labels: true, Secrets: true, Software: true},
			},
		}, nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error { return nil }
	ds.GetMDMProfileChecksumsFunc = func(ctx context.Context, teamID uint) (*fleet.MDMProfileChecksums, error) {
		return &fleet.MDMProfileChecksums{}, nil
	}
	ds.BatchSetMDMProfilesFunc = func(
		ctx context.Context, tmID *uint, macProfiles []*fleet.MDMAppleConfigProfile, winProfiles []*fleet.MDMWindowsConfigProfile,
		macDecls []*fleet.MDMAppleDeclaration, androidProfiles []*fleet.MDMAndroidConfigProfile, vars []fleet.MDMProfileIdentifierFleetVariables,
	) (updates fleet.MDMProfilesUpdates, err error) {
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.BulkSetPendingMDMHostProfilesFunc = func(
		ctx context.Context, hostIDs []uint, teamIDs []uint, profileUUIDs []string, hostUUIDs []string,
	) (updates fleet.MDMProfilesUpdates, err error) {
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
		return []*fleet.LabelSpec{
			{Name: "existing-label", LabelType: fleet.LabelTypeRegular, LabelMembershipType: fleet.LabelMembershipTypeDynamic, Query: "SELECT 1"},
		}, nil
	}
	ds.ApplyLabelSpecsWithAuthorFunc = func(ctx context.Context, specs []*fleet.LabelSpec, authorID *uint) error {
		return errors.New("unexpected ApplyLabelSpecsWithAuthorFunc call - should not apply labels when excepted")
	}
	ds.DeleteLabelFunc = testing_utils.RecordDeletedLabelNames(ds, &deletedLabels)
	ds.ApplyEnrollSecretsFunc = func(ctx context.Context, teamID *uint, secrets []*fleet.EnrollSecret) error {
		return errors.New("unexpected ApplyEnrollSecretsFunc call - should not apply enroll secrets when excepted")
	}
	var savedTeam *fleet.Team
	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		if savedTeam != nil && savedTeam.Name == name {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	ds.BatchInsertVPPAppsFunc = func(ctx context.Context, apps []*fleet.VPPApp) error { return nil }
	ds.NewTeamFunc = func(ctx context.Context, newTeam *fleet.Team) (*fleet.Team, error) {
		newTeam.ID = 1
		savedTeam = newTeam
		return newTeam, nil
	}
	ds.SaveTeamFunc = func(ctx context.Context, team *fleet.Team) (*fleet.Team, error) {
		savedTeam = team
		return team, nil
	}
	// Global config that omits labels, secrets, and software
	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(`
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    org_name: Test
controls:
policies:
agent_options:
`)
	require.NoError(t, err)

	_, err = runAppNoChecks([]string{"gitops", "-f", globalFile.Name()})
	require.NoError(t, err)

	// Labels should NOT have been deleted (excepted)
	assert.Empty(t, deletedLabels, "labels should be preserved when excepted and key is omitted")
	// Secrets should NOT have been applied (excepted)
	assert.Nil(t, appliedSecrets, "secrets should be preserved when excepted and key is omitted")
	// Software is global — not applicable (software exceptions only apply to team configs)
	// so we don't assert on appliedSoftware here.

	// Team secrets and software preservation are verified in the integration test
	// TestOmittedTopLevelKeysFleet, since both are applied as part of the team spec payload
	// (not via separate mock-trackable calls).
}

// TestGitOpsSoftwareExceptionPolicyValidation verifies that when software is excepted
// and the software: key is omitted from YAML, policies with install_software references
// (hash_sha256 for packages, app_store_id for VPP apps) still validate successfully
// against server-side software data.
func TestGitOpsSoftwareExceptionPolicyValidation(t *testing.T) {
	policySpecsByTeam := make(map[string][]*fleet.PolicySpec)
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:       license,
			KeyValueStore: testing_utils.NewMemKeyValueStore(),
		},
	)
	setupEmptyGitOpsMocks(ds)

	// --- Shared mocks ---
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			GitOpsConfig: fleet.GitOpsConfig{
				Exceptions: fleet.GitOpsExceptions{Labels: true, Secrets: true, Software: true},
			},
		}, nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error { return nil }
	ds.GetMDMProfileChecksumsFunc = func(ctx context.Context, teamID uint) (*fleet.MDMProfileChecksums, error) {
		return &fleet.MDMProfileChecksums{}, nil
	}
	ds.BatchSetMDMProfilesFunc = func(
		ctx context.Context, tmID *uint, macProfiles []*fleet.MDMAppleConfigProfile, winProfiles []*fleet.MDMWindowsConfigProfile,
		macDecls []*fleet.MDMAppleDeclaration, androidProfiles []*fleet.MDMAndroidConfigProfile, vars []fleet.MDMProfileIdentifierFleetVariables,
	) (updates fleet.MDMProfilesUpdates, err error) {
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.BulkSetPendingMDMHostProfilesFunc = func(
		ctx context.Context, hostIDs []uint, teamIDs []uint, profileUUIDs []string, hostUUIDs []string,
	) (updates fleet.MDMProfilesUpdates, err error) {
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.ListTeamsFunc = func(ctx context.Context, filter fleet.TeamFilter, opt fleet.ListOptions) ([]*fleet.Team, error) {
		return []*fleet.Team{{ID: 1, Name: "Test Fleet"}}, nil
	}
	setupDefaultTeamConfigMocks(ds)
	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		if name == "Test Fleet" {
			return &fleet.Team{ID: 1, Name: "Test Fleet"}, nil
		}
		return nil, &notFoundError{}
	}
	ds.SaveTeamFunc = func(ctx context.Context, team *fleet.Team) (*fleet.Team, error) {
		return team, nil
	}
	ds.IsEnrollSecretAvailableFunc = func(ctx context.Context, secret string, isNew bool, teamID *uint) (bool, error) {
		return true, nil
	}
	ds.ApplyPolicySpecsFunc = func(ctx context.Context, authorID uint, specs []*fleet.PolicySpec) error {
		policySpecsByTeam[specs[0].Team] = specs
		return nil
	}

	// Server-side software for "Test Fleet" (teamID=1) and Unassigned (teamID=0).
	// This is what the pre-fetch will retrieve and inject as synthetic data into the parser.
	// For team software, page 0 returns a full page of bogus results to exercise pagination,
	// and page 1 returns the actual software that policies reference.
	ds.ListSoftwareTitlesFunc = func(ctx context.Context, opt fleet.SoftwareTitleListOptions, tmFilter fleet.TeamFilter) ([]fleet.SoftwareTitleListResult, int, *fleet.PaginationMetadata, error) {
		if opt.TeamID != nil && *opt.TeamID == 0 {
			// No-team software — single page
			return []fleet.SoftwareTitleListResult{
				{
					ID:         30,
					Name:       "No-Team Package",
					HashSHA256: ptr.String("eeee1111eeee1111eeee1111eeee1111eeee1111eeee1111eeee1111eeee1111"),
					Packages: []fleet.SoftwarePackageListItem{{
						InstallerID: 30,
						HashSHA256:  "eeee1111eeee1111eeee1111eeee1111eeee1111eeee1111eeee1111eeee1111",
						Name:        "noteam-pkg.deb",
						Platform:    "linux",
						Version:     "2.0",
						PackageURL:  new("https://example.com/noteam-pkg.deb"),
					}},
				},
			}, 1, nil, nil
		}
		// Team software — paginated
		if opt.ListOptions.Page == 0 {
			// Page 0: full page of bogus packages that don't match any policy references.
			bogus := make([]fleet.SoftwareTitleListResult, opt.ListOptions.PerPage)
			for i := range bogus {
				bogus[i] = fleet.SoftwareTitleListResult{
					ID:         uint(1000 + i),
					Name:       fmt.Sprintf("Bogus Package %d", i),
					HashSHA256: ptr.String(fmt.Sprintf("%064x", i)),
					Packages: []fleet.SoftwarePackageListItem{{
						HashSHA256: fmt.Sprintf("%064x", i),
						Name:       fmt.Sprintf("bogus-%d.deb", i),
						Platform:   "linux",
						Version:    "0.0.1",
						PackageURL: ptr.String(fmt.Sprintf("https://example.com/bogus-%d.deb", i)),
					}},
				}
			}
			return bogus, int(opt.ListOptions.PerPage), nil, nil //nolint:gosec // dismiss G115
		}
		// Page 1: the real software that policies reference.
		return []fleet.SoftwareTitleListResult{
			{
				ID:         10,
				Name:       "Custom Package",
				HashSHA256: ptr.String("a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6abcd"),
				Packages: []fleet.SoftwarePackageListItem{{
					InstallerID: 10,
					HashSHA256:  "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6abcd",
					Name:        "custom-pkg.deb",
					Platform:    "linux",
					Version:     "1.0",
					PackageURL:  new("https://example.com/custom-pkg.deb"),
				}},
			},
			{
				ID:         50,
				Name:       "Multi Package",
				HashSHA256: new("1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa"),
				Packages: []fleet.SoftwarePackageListItem{
					{
						InstallerID: 51,
						HashSHA256:  "1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa",
						Name:        "multi-pkg-amd64.deb",
						Platform:    "linux",
						Version:     "1.0",
						PackageURL:  new("https://example.com/multi-pkg-amd64.deb"),
					},
					{
						InstallerID: 52,
						HashSHA256:  "2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb",
						Name:        "multi-pkg-arm64.deb",
						Platform:    "linux",
						Version:     "1.0",
						PackageURL:  new("https://example.com/multi-pkg-arm64.deb"),
					},
				},
			},
			{
				ID:           20,
				Name:         "VPP App",
				AppStoreApps: []fleet.AppStoreAppListItem{{AppStoreID: "5128675309", Platform: fleet.MacOSPlatform}},
			},
			{
				ID:         40,
				Name:       "Zoom",
				HashSHA256: ptr.String("fma1fma1fma1fma1fma1fma1fma1fma1fma1fma1fma1fma1fma1fma1fma1fma1"),
				Packages: []fleet.SoftwarePackageListItem{{
					InstallerID:          40,
					HashSHA256:           "fma1fma1fma1fma1fma1fma1fma1fma1fma1fma1fma1fma1fma1fma1fma1fma1",
					Name:                 "zoom.pkg",
					Platform:             "darwin",
					Version:              "6.0",
					FleetMaintainedAppID: ptr.Uint(100),
				}},
			},
		}, 3, nil, nil
	}
	ds.ListAvailableFleetMaintainedAppsFunc = func(ctx context.Context, teamID *uint, opt fleet.MaintainedAppListOptions) ([]fleet.MaintainedApp, *fleet.PaginationMetadata, error) {
		return []fleet.MaintainedApp{
			{ID: 100, Slug: "zoom/darwin"},
		}, nil, nil
	}

	// Config files that omit software: but have policies referencing server-side software
	tmpDir := t.TempDir()
	globalFile := filepath.Join(tmpDir, "default.yml")
	require.NoError(t, os.WriteFile(globalFile, []byte(`
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    org_name: Test
controls:
policies:
agent_options:
reports:
`), 0o644))

	teamFile := filepath.Join(tmpDir, "test-team.yml")
	require.NoError(t, os.WriteFile(teamFile, []byte(`
name: Test Fleet
policies:
  - name: Package Policy
    query: SELECT 1
    install_software:
      hash_sha256: a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6abcd
  - name: Multi Package First Policy
    query: SELECT 1
    install_software:
      hash_sha256: 1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa
  - name: Multi Package Second Policy
    query: SELECT 1
    install_software:
      hash_sha256: 2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb
  - name: VPP Policy
    query: SELECT 1
    install_software:
      app_store_id: "5128675309"
  - name: FMA Policy
    query: SELECT 1
    install_software:
      fleet_maintained_app_slug: zoom/darwin
agent_options:
reports:
`), 0o644))

	unassignedFile := filepath.Join(tmpDir, "unassigned.yml")
	require.NoError(t, os.WriteFile(unassignedFile, []byte(`
name: Unassigned
policies:
  - name: No-Team Package Policy
    query: SELECT 1
    install_software:
      hash_sha256: eeee1111eeee1111eeee1111eeee1111eeee1111eeee1111eeee1111eeee1111
`), 0o644))

	// Run gitops — should succeed because the synthetic software injection
	// provides the server-side data for policy validation on both team and no-team.
	_, err := runAppNoChecks([]string{"gitops", "-f", globalFile, "-f", teamFile, "-f", unassignedFile})
	require.NoError(t, err, "gitops should succeed when policies reference server-side software and software is excepted")
	// Check that policies for "Test Fleet" contained the expected software title IDs.
	testFleetPolicySpecs := policySpecsByTeam["Test Fleet"]
	require.Len(t, testFleetPolicySpecs, 5, "expected 5 policies for Test Fleet")
	for _, spec := range testFleetPolicySpecs {
		switch spec.Name {
		case "Package Policy":
			assert.Equal(t, uint(10), *spec.SoftwareTitleID, "expected server-side software ID to be injected into Package Policy spec")
		case "Multi Package First Policy":
			assert.Equal(t, uint(50), *spec.SoftwareTitleID, "expected the first package to resolve to the multi package title")
			assert.Equal(t, uint(51), *spec.SoftwarePackageID, "expected the first package's installer ID to be pinned")
		case "Multi Package Second Policy":
			assert.Equal(t, uint(50), *spec.SoftwareTitleID, "expected the second package to resolve to the multi package title")
			assert.Equal(t, uint(52), *spec.SoftwarePackageID, "expected the second package's installer ID to be pinned")
		case "VPP Policy":
			assert.Equal(t, uint(20), *spec.SoftwareTitleID, "expected server-side software ID to be injected into VPP Policy spec")
		case "FMA Policy":
			assert.Equal(t, uint(40), *spec.SoftwareTitleID, "expected server-side software ID to be injected into FMA Policy spec")
		default:
			t.Errorf("unexpected policy name: %s", spec.Name)
		}
	}
	// Check that no-team policy also had the expected software title ID.
	noTeamPolicySpecs := policySpecsByTeam[fleet.DisplayNameNoTeam]
	require.Len(t, noTeamPolicySpecs, 1, "expected 1 no-team policy")
	assert.Equal(t, uint(30), *noTeamPolicySpecs[0].SoftwareTitleID, "expected server-side software ID to be injected into no-team policy spec")
}

// TestGitOpsNoExceptionsClearOmittedKeys verifies that when exceptions are OFF,
// omitting keys from YAML clears existing data.
func TestGitOpsNoExceptionsClearOmittedKeys(t *testing.T) {
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:       license,
			KeyValueStore: testing_utils.NewMemKeyValueStore(),
		},
	)

	setupEmptyGitOpsMocks(ds)

	// Tracking variables
	appliedSecrets := []*fleet.EnrollSecret{
		{Secret: "existing-secret"},
		{Secret: "another-secret"},
	}
	var deletedLabels []string

	savedTeam := &fleet.Team{
		Name:    "TestTeam",
		ID:      1,
		Secrets: []*fleet.EnrollSecret{{Secret: "existing-secret"}},
		Config: fleet.TeamConfig{
			Software: &fleet.SoftwareSpec{
				Packages:            optjson.SetSlice([]fleet.SoftwarePackageSpec{{URL: "http://example.com"}}),
				FleetMaintainedApps: optjson.SetSlice([]fleet.MaintainedAppSpec{{Slug: "someapp"}}),
				AppStoreApps:        optjson.SetSlice([]fleet.TeamSpecAppStoreApp{{AppStoreID: "someapp"}}),
			},
		},
	}

	// --- Shared mocks (all exceptions OFF) ---
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			GitOpsConfig: fleet.GitOpsConfig{
				Exceptions: fleet.GitOpsExceptions{}, // all false
			},
		}, nil
	}
	ds.ListTeamsFunc = func(ctx context.Context, filter fleet.TeamFilter, opt fleet.ListOptions) ([]*fleet.Team, error) {
		return []*fleet.Team{savedTeam}, nil
	}
	existingLabel := &fleet.LabelSpec{ID: 1, Name: "existing-label", LabelType: fleet.LabelTypeRegular, LabelMembershipType: fleet.LabelMembershipTypeDynamic, Query: "SELECT 1"}
	existingTeamLabel := &fleet.LabelSpec{ID: 2, Name: "existing-team-label", LabelType: fleet.LabelTypeRegular, LabelMembershipType: fleet.LabelMembershipTypeDynamic, Query: "SELECT 1", TeamID: new(uint(1))}
	ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
		if filter.TeamID != nil && *filter.TeamID == 1 {
			return []*fleet.LabelSpec{existingTeamLabel}, nil
		}
		return []*fleet.LabelSpec{existingLabel}, nil
	}
	ds.LabelFunc = testing_utils.LabelsByID(existingLabel, existingTeamLabel)
	ds.ApplyLabelSpecsWithAuthorFunc = func(ctx context.Context, specs []*fleet.LabelSpec, authorID *uint) error {
		return errors.New("unexpected ApplyLabelSpecsWithAuthorFunc call - should not apply labels when all are deleted")
	}
	ds.DeleteLabelFunc = testing_utils.RecordDeletedLabelNames(ds, &deletedLabels)
	ds.ApplyEnrollSecretsFunc = func(ctx context.Context, teamID *uint, secrets []*fleet.EnrollSecret) error {
		appliedSecrets = secrets
		return nil
	}
	ds.TeamByFilenameFunc = func(ctx context.Context, filename string) (*fleet.Team, error) {
		return savedTeam, nil
	}
	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		if savedTeam != nil && savedTeam.Name == name {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	ds.SaveTeamFunc = func(ctx context.Context, team *fleet.Team) (*fleet.Team, error) {
		savedTeam = team
		return team, nil
	}
	ds.IsEnrollSecretAvailableFunc = func(ctx context.Context, secret string, isNew bool, teamID *uint) (bool, error) {
		return true, nil
	}

	// Global config that omits labels and secrets
	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(`
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    org_name: Test
controls:
policies:
agent_options:
`)
	require.NoError(t, err)

	_, err = runAppNoChecks([]string{"gitops", "-f", globalFile.Name()})
	require.NoError(t, err)

	// Labels SHOULD have been deleted (not excepted, key omitted)
	assert.Equal(t, []string{"existing-label"}, deletedLabels, "labels should be cleared when not excepted and key is omitted")
	// Secrets SHOULD have been applied as empty (not excepted, key omitted)
	assert.NotNil(t, appliedSecrets, "secrets should be cleared when not excepted and key is omitted")
	assert.Empty(t, appliedSecrets, "secrets should be applied as empty list")

	// Clear out deletedLabels
	deletedLabels = nil
	// Clear out appliedSecrets
	appliedSecrets = nil

	// Now test team config: omit secrets and software
	teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = teamFile.WriteString(`
name: TestTeam
controls:
policies:
agent_options:
`)
	require.NoError(t, err)
	_, err = runAppNoChecks([]string{"gitops", "-f", teamFile.Name()})
	require.NoError(t, err)
	// Check that secrets is empty on the saved team
	assert.NotNil(t, savedTeam.Secrets, "team secrets should not be nil")
	assert.Empty(t, savedTeam.Secrets, "team secrets should be cleared when not excepted and key is omitted")
	// Labels SHOULD have been deleted (not excepted, key omitted)
	assert.Equal(t, []string{"existing-team-label"}, deletedLabels, "labels should be cleared when not excepted and key is omitted")
	// Software clearing requires enterprise setup, which is tested in the integration test TestOmittedTopLevelKeysFleet.
}

func TestGitOpsBasicTeam(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:       license,
			KeyValueStore: testing_utils.NewMemKeyValueStore(),
		},
	)

	// Mock Apple GDMF API (required for validating OS update minimum version settings)
	mdmtest.StartNewAppleGDMFTestServer(t)

	const secret = "TestSecret"

	setupEmptyGitOpsMocks(ds)
	// Mock DefaultTeamConfig functions for No Team webhook settings

	team := &fleet.Team{
		ID:        1,
		CreatedAt: time.Now(),
		Name:      teamName,
	}
	var savedTeam *fleet.Team
	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		if name == teamName && savedTeam != nil {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	ds.TeamByFilenameFunc = func(ctx context.Context, filename string) (*fleet.Team, error) {
		if savedTeam != nil && *savedTeam.Filename == filename {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	// Track default team config for team 0
	defaultTeamConfig := &fleet.TeamConfig{}

	ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
		if tid == 0 {
			// Return a mock team 0 with the default config
			return &fleet.TeamLite{
				ID:     0,
				Name:   fleet.DisplayNameNoTeam,
				Config: defaultTeamConfig.ToLite(),
			}, nil
		}
		if tid == team.ID {
			return savedTeam.ToTeamLite(), nil
		}
		return nil, nil
	}

	ds.DefaultTeamConfigFunc = func(ctx context.Context) (*fleet.TeamConfig, error) {
		return defaultTeamConfig, nil
	}

	ds.SaveDefaultTeamConfigFunc = func(ctx context.Context, config *fleet.TeamConfig) error {
		defaultTeamConfig = config
		return nil
	}
	var enrolledTeamSecrets []*fleet.EnrollSecret
	ds.NewTeamFunc = func(ctx context.Context, newTeam *fleet.Team) (*fleet.Team, error) {
		newTeam.ID = team.ID
		savedTeam = newTeam
		enrolledTeamSecrets = newTeam.Secrets
		return newTeam, nil
	}
	ds.IsEnrollSecretAvailableFunc = func(ctx context.Context, secret string, isNew bool, teamID *uint) (bool, error) {
		return true, nil
	}
	ds.SaveTeamFunc = func(ctx context.Context, team *fleet.Team) (*fleet.Team, error) {
		savedTeam = team
		return team, nil
	}
	ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
		require.Len(t, names, 1)
		switch names[0] {
		case fleet.BuiltinLabelMacOS14Plus:
			return map[string]uint{fleet.BuiltinLabelMacOS14Plus: 1}, nil
		case fleet.BuiltinLabelIOS:
			return map[string]uint{fleet.BuiltinLabelIOS: 2}, nil
		case fleet.BuiltinLabelIPadOS:
			return map[string]uint{fleet.BuiltinLabelIPadOS: 3}, nil
		default:
			return nil, &notFoundError{}
		}
	}
	ds.ApplyEnrollSecretsFunc = func(ctx context.Context, teamID *uint, secrets []*fleet.EnrollSecret) error {
		enrolledTeamSecrets = secrets
		return nil
	}
	ds.HasAppleUpdateConfigProfileConfiguredFunc = func(ctx context.Context, teamID uint) (bool, error) {
		return false, nil
	}
	tmpFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)

	t.Setenv("TEST_SECRET", "")

	_, err = tmpFile.WriteString(
		`
controls:
  macos_updates:
    deadline: "2025-10-10"
    minimum_version: "14.6.1"
    update_new_hosts: false
  ios_updates:
    deadline: "2024-10-10"
    minimum_version: "17.6"
  ipados_updates:
    deadline: "2025-11-11"
    minimum_version: "17.6"
queries:
policies:
agent_options:
labels:
name: ${TEST_TEAM_NAME}
settings:
  secrets: ${TEST_SECRET}
software:
`,
	)
	require.NoError(t, err)

	// DoGitOps error
	t.Setenv("TEST_TEAM_NAME", "")
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "'name' is required")

	// The removed name "No team" fails, however it is capitalized (dry and real).
	noTeamNameEntry, ok := removednames.Find(removednames.KindYAMLValue, "name: No team", "")
	require.True(t, ok)
	t.Setenv("TEST_TEAM_NAME", "no TEam")
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name(), "--dry-run"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), noTeamNameEntry.Message())
	t.Setenv("TEST_TEAM_NAME", "no TEam")
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), noTeamNameEntry.Message())
	t.Setenv("TEST_TEAM_NAME", "unassigned")
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), fmt.Sprintf("file `%s` for unassigned hosts must be named `unassigned.yml`", tmpFile.Name()))
	t.Setenv("TEST_TEAM_NAME", "unAsSIgNeD")
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), fmt.Sprintf("file `%s` for unassigned hosts must be named `unassigned.yml`", tmpFile.Name()))

	t.Setenv("TEST_TEAM_NAME", "All teams")
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name(), "--dry-run"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `is a reserved fleet name`)

	t.Setenv("TEST_TEAM_NAME", "All TEAMS")
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `is a reserved fleet name`)

	t.Setenv("TEST_TEAM_NAME", "Un-assigned")
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name(), "--dry-run"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"Un-assigned" is too similar to the reserved name "Unassigned"`)

	// Dry run
	t.Setenv("TEST_TEAM_NAME", teamName)
	_ = runAppForTest(t, []string{"gitops", "-f", tmpFile.Name(), "--dry-run"})
	assert.Nil(t, savedTeam)

	// Real run
	_ = runAppForTest(t, []string{"gitops", "-f", tmpFile.Name()})
	require.NotNil(t, savedTeam)
	assert.Equal(t, teamName, savedTeam.Name)
	assert.Empty(t, enrolledTeamSecrets)
	assert.True(t, savedTeam.Config.Features.EnableSoftwareInventory)
	// historical_data sub-keys default to true on team gitops applies that
	// don't pin them — same carve-out as enable_software_inventory above.
	assert.True(t, savedTeam.Config.Features.HistoricalData.Uptime,
		"team gitops defaults historical_data.uptime to true")
	assert.True(t, savedTeam.Config.Features.HistoricalData.Vulnerabilities,
		"team gitops defaults historical_data.vulnerabilities to true")

	assert.Equal(t, "2025-10-10", savedTeam.Config.MDM.MacOSUpdates.Deadline.Value)
	assert.Equal(t, "14.6.1", savedTeam.Config.MDM.MacOSUpdates.MinimumVersion.Value)

	// Ensure the default value (if deadline and minimum_version are set) can be overriden with explicit setting
	assert.Equal(t, optjson.SetBool(false), savedTeam.Config.MDM.MacOSUpdates.UpdateNewHosts)

	// The previous run created the team, so let's rerun with an existing team
	_ = runAppForTest(t, []string{"gitops", "-f", tmpFile.Name()})
	assert.Empty(t, enrolledTeamSecrets)

	// Add a secret
	t.Setenv("TEST_SECRET", fmt.Sprintf("[{\"secret\":\"%s\"}]", secret))
	_ = runAppForTest(t, []string{"gitops", "-f", tmpFile.Name()})
	require.Len(t, enrolledTeamSecrets, 1)
	assert.Equal(t, secret, enrolledTeamSecrets[0].Secret)
}

// TestGitOpsTeamLabelAndProfileSameApply verifies issue #44046: a single
// `fleetctl gitops` run can declare a new fleet-scoped label AND a profile
// referencing that label by name. Before the fix, `fleetctl gitops` applied
// fleet profiles inside `ApplyGroup` before applying fleet-scoped labels, so
// the server-side label-existence validator rejected the profile apply with
// "Couldn't update. Label %q doesn't exist."
//
// The mocked `LabelIDsByName` here only resolves a label name once
// `ApplyLabelSpecsWithAuthor` has been called for it, which mirrors the
// real DB behavior and would fail the test without the ordering fix.
func TestGitOpsTeamLabelAndProfileSameApply(t *testing.T) {
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}

	testCert, testKey, err := apple_mdm.NewSCEPCACertKey()
	require.NoError(t, err)
	testCertPEM := tokenpki.PEMCertificate(testCert.Raw)
	testKeyPEM := tokenpki.PEMRSAPrivateKey(testKey)
	fleetCfg := config.TestConfig()
	config.SetTestMDMConfig(t, &fleetCfg, testCertPEM, testKeyPEM, "../../../server/service/testdata")

	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:          license,
			MDMStorage:       new(mdmmock.MDMAppleStore),
			MDMPusher:        testing_utils.MockPusher{},
			FleetConfig:      &fleetCfg,
			NoCacheDatastore: true,
			KeyValueStore:    testing_utils.NewMemKeyValueStore(),
		},
	)

	mdmtest.StartNewAppleGDMFTestServer(t)

	setupEmptyGitOpsMocks(ds)
	setupDefaultTeamConfigMocks(ds)

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{EnabledAndConfigured: true},
		}, nil
	}

	// Track which labels exist "in the database." A label is considered to
	// exist only after ApplyLabelSpecsWithAuthor has been called for it.
	// This mirrors real DB behavior and exercises the ordering requirement
	// that motivated the fix.
	var (
		mu                sync.Mutex
		appliedLabels     = map[string]struct{}{}
		applyOrder        int
		applyLabelOrder   int
		batchProfileOrder int
	)

	ds.ApplyLabelSpecsWithAuthorFunc = func(ctx context.Context, specs []*fleet.LabelSpec, authorID *uint) error {
		mu.Lock()
		defer mu.Unlock()
		applyOrder++
		if applyLabelOrder == 0 {
			applyLabelOrder = applyOrder
		}
		for _, s := range specs {
			appliedLabels[s.Name] = struct{}{}
		}
		return nil
	}
	labelExists := func(name string) bool {
		// builtin labels are always "in the DB"; mocked manual labels are
		// only present after ApplyLabelSpecsWithAuthor has been called for them
		if _, ok := appliedLabels[name]; ok {
			return true
		}
		return name == fleet.BuiltinLabelMacOS14Plus ||
			name == fleet.BuiltinLabelIOS ||
			name == fleet.BuiltinLabelIPadOS
	}
	ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
		mu.Lock()
		defer mu.Unlock()
		out := map[string]uint{}
		for i, name := range names {
			if labelExists(name) {
				out[name] = uint(100 + i)
			}
		}
		return out, nil
	}
	ds.LabelsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]*fleet.Label, error) {
		mu.Lock()
		defer mu.Unlock()
		out := map[string]*fleet.Label{}
		for i, name := range names {
			if labelExists(name) {
				out[name] = &fleet.Label{ID: uint(100 + i), Name: name}
			}
		}
		return out, nil
	}

	ds.GetMDMProfileChecksumsFunc = func(ctx context.Context, teamID uint) (*fleet.MDMProfileChecksums, error) {
		return &fleet.MDMProfileChecksums{}, nil
	}

	ds.BatchSetMDMProfilesFunc = func(
		ctx context.Context, tmID *uint, macProfiles []*fleet.MDMAppleConfigProfile,
		winProfiles []*fleet.MDMWindowsConfigProfile, macDecls []*fleet.MDMAppleDeclaration,
		androidProfiles []*fleet.MDMAndroidConfigProfile, vars []fleet.MDMProfileIdentifierFleetVariables,
	) (fleet.MDMProfilesUpdates, error) {
		mu.Lock()
		applyOrder++
		if batchProfileOrder == 0 {
			batchProfileOrder = applyOrder
		}
		mu.Unlock()
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.NewMDMAppleConfigProfileFunc = func(ctx context.Context, profile fleet.MDMAppleConfigProfile, vars []fleet.FleetVarName) (*fleet.MDMAppleConfigProfile, error) {
		return &profile, nil
	}

	var savedTeam *fleet.Team
	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		if savedTeam != nil && savedTeam.Name == name {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	ds.TeamByFilenameFunc = func(ctx context.Context, filename string) (*fleet.Team, error) {
		if savedTeam != nil && savedTeam.Filename != nil && *savedTeam.Filename == filename {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	ds.TeamWithExtrasFunc = func(ctx context.Context, tid uint) (*fleet.Team, error) {
		if savedTeam != nil && tid == savedTeam.ID {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
		if savedTeam != nil && tid == savedTeam.ID {
			return savedTeam.ToTeamLite(), nil
		}
		return nil, &notFoundError{}
	}
	ds.NewTeamFunc = func(ctx context.Context, newTeam *fleet.Team) (*fleet.Team, error) {
		newTeam.ID = 1
		savedTeam = newTeam
		return newTeam, nil
	}
	ds.SaveTeamFunc = func(ctx context.Context, team *fleet.Team) (*fleet.Team, error) {
		savedTeam = team
		return team, nil
	}

	// Write a minimal mobileconfig fixture and a team YAML referencing it.
	tmpDir := t.TempDir()
	mobileConfigPath := filepath.Join(tmpDir, "test-profile.mobileconfig")
	mobileConfigContent, err := os.ReadFile("./testdata/gitops/lib/macos-password.mobileconfig")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(mobileConfigPath, mobileConfigContent, 0o600))

	teamYAMLPath := filepath.Join(tmpDir, "team.yml")
	require.NoError(t, os.WriteFile(teamYAMLPath, fmt.Appendf(nil, `
name: "Test Label Order Team"
settings:
  secrets:
    - secret: "ABC"
queries:
policies:
agent_options:
software:
controls:
  apple_settings:
    configuration_profiles:
      - path: %s
        labels_include_any:
          - new-team-label
labels:
  - name: new-team-label
    label_membership_type: manual
    hosts: []
`, mobileConfigPath), 0o600))

	_, err = runAppNoChecks([]string{"gitops", "-f", teamYAMLPath})
	require.NoError(t, err, "fleetctl gitops should succeed when a new label and a profile referencing it are declared in the same fleet YAML (issue #44046)")

	require.NotNil(t, savedTeam, "fleet should have been created")
	assert.Equal(t, "Test Label Order Team", savedTeam.Name)

	mu.Lock()
	require.NotZero(t, applyLabelOrder, "ApplyLabelSpecsWithAuthor should have been called")
	require.NotZero(t, batchProfileOrder, "BatchSetMDMProfiles should have been called")
	assert.Less(t, applyLabelOrder, batchProfileOrder,
		"labels must apply before profiles for label-references in profiles to validate")
	mu.Unlock()

	// Dry-run against the same fleet/YAML must also succeed (would error if
	// label resolution happened too early in dry-run output paths) and the
	// label-apply log line must appear before the profile-apply log line.
	mu.Lock()
	applyLabelOrder = 0
	batchProfileOrder = 0
	applyOrder = 0
	mu.Unlock()
	dryRunBuf, err := runAppNoChecks([]string{"gitops", "-f", teamYAMLPath, "--dry-run"})
	require.NoError(t, err, "fleetctl gitops --dry-run should succeed with new label and profile in same fleet YAML")
	dryRunOut := dryRunBuf.String()

	// In dry-run for a brand-new fleet, the labels log line must appear and
	// must precede the profile log line. Pre-fix, the early return in
	// DoGitOps' fleet branch fired before doGitOpsLabels could log anything.
	labelIdx := strings.Index(dryRunOut, "would've created 1 label")
	profileIdx := strings.Index(dryRunOut, "would've applied MDM profiles")
	require.NotEqual(t, -1, labelIdx, "dry-run output should mention label apply; got: %s", dryRunOut)
	require.NotEqual(t, -1, profileIdx, "dry-run output should mention profile apply; got: %s", dryRunOut)
	assert.Less(t, labelIdx, profileIdx, "label-apply log line should precede profile-apply log line in dry-run output")
}

func TestGitOpsFullGlobal(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables
	// mdm test configuration must be set so that activating windows MDM works.
	testCert, testKey, err := apple_mdm.NewSCEPCACertKey()
	require.NoError(t, err)
	testCertPEM := tokenpki.PEMCertificate(testCert.Raw)
	testKeyPEM := tokenpki.PEMRSAPrivateKey(testKey)
	fleetCfg := config.TestConfig()
	config.SetTestMDMConfig(t, &fleetCfg, testCertPEM, testKeyPEM, "../../../server/service/testdata")

	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:          license,
			MDMStorage:       new(mdmmock.MDMAppleStore),
			MDMPusher:        testing_utils.MockPusher{},
			FleetConfig:      &fleetCfg,
			NoCacheDatastore: true,
			KeyValueStore:    testing_utils.NewMemKeyValueStore(),
		},
	)
	setupEmptyGitOpsMocks(ds)

	// Tracking variables for mock side effects, reset between subtests.
	var appliedScripts []*fleet.Script
	var appliedMacProfiles []*fleet.MDMAppleConfigProfile
	var appliedWinProfiles []*fleet.MDMWindowsConfigProfile
	var appliedPolicySpecs []*fleet.PolicySpec
	var appliedQueries []*fleet.Query
	var appliedLabelSpecs []*fleet.LabelSpec
	var deletedLabels []string
	var enrolledSecrets []*fleet.EnrollSecret
	var savedAppConfig *fleet.AppConfig
	var policyDeleted bool
	var queryDeleted bool
	var deletedPolicyIDs []uint
	var deletedQueryIDs []uint

	ds.BatchSetScriptsFunc = func(ctx context.Context, tmID *uint, scripts []*fleet.Script) ([]fleet.ScriptResponse, error) {
		appliedScripts = scripts
		var scriptResponses []fleet.ScriptResponse
		for _, script := range scripts {
			scriptResponses = append(scriptResponses, fleet.ScriptResponse{
				ID:     script.ID,
				Name:   script.Name,
				TeamID: script.TeamID,
			})
		}
		return scriptResponses, nil
	}
	ds.GetMDMProfileChecksumsFunc = func(ctx context.Context, teamID uint) (*fleet.MDMProfileChecksums, error) {
		return &fleet.MDMProfileChecksums{}, nil
	}
	ds.BatchSetMDMProfilesFunc = func(
		ctx context.Context, tmID *uint, macProfiles []*fleet.MDMAppleConfigProfile, winProfiles []*fleet.MDMWindowsConfigProfile, macDecls []*fleet.MDMAppleDeclaration, androidProfiles []*fleet.MDMAndroidConfigProfile, vars []fleet.MDMProfileIdentifierFleetVariables,
	) (updates fleet.MDMProfilesUpdates, err error) {
		appliedMacProfiles = macProfiles
		appliedWinProfiles = winProfiles
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.BulkSetPendingMDMHostProfilesFunc = func(ctx context.Context, hostIDs, teamIDs []uint, profileUUIDs, hostUUIDs []string,
	) (updates fleet.MDMProfilesUpdates, err error) {
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.NewJobFunc = func(ctx context.Context, job *fleet.Job) (*fleet.Job, error) {
		return job, nil
	}

	// Policies
	policy := fleet.Policy{}
	policy.ID = 1
	policy.Name = "Policy to delete"
	ds.ListTeamPoliciesFunc = func(
		ctx context.Context, teamID uint, opts fleet.ListOptions, iopts fleet.ListOptions, automationType fleet.PolicyAutomationType, platform string,
	) (teamPolicies []*fleet.Policy, inheritedPolicies []*fleet.Policy, err error) {
		return nil, nil, nil
	}
	ds.ListGlobalPoliciesFunc = func(ctx context.Context, opts fleet.ListOptions, platform string) ([]*fleet.Policy, error) {
		return []*fleet.Policy{&policy}, nil
	}
	ds.PoliciesByIDFunc = func(ctx context.Context, ids []uint) (map[uint]*fleet.Policy, error) {
		if slices.Contains(ids, 1) {
			return map[uint]*fleet.Policy{1: &policy}, nil
		}
		return nil, nil
	}
	ds.DeleteGlobalPoliciesFunc = func(ctx context.Context, ids []uint) ([]uint, error) {
		policyDeleted = true
		deletedPolicyIDs = ids
		return ids, nil
	}
	ds.ApplyPolicySpecsFunc = func(ctx context.Context, authorID uint, specs []*fleet.PolicySpec) error {
		appliedPolicySpecs = specs
		return nil
	}

	// Queries
	query := fleet.Query{}
	query.ID = 1
	query.Name = "Query to delete"
	ds.ListQueriesFunc = func(ctx context.Context, opts fleet.ListQueryOptions) ([]*fleet.Query, int, int, *fleet.PaginationMetadata, error) {
		return []*fleet.Query{&query}, 1, 0, nil, nil
	}
	ds.DeleteQueriesFunc = func(ctx context.Context, ids []uint) (uint, error) {
		queryDeleted = true
		deletedQueryIDs = ids
		return 1, nil
	}
	ds.QueryFunc = func(ctx context.Context, id uint) (*fleet.Query, error) {
		if id == query.ID {
			return &query, nil
		}
		return nil, nil
	}
	ds.QueryByNameFunc = func(ctx context.Context, teamID *uint, name string) (*fleet.Query, error) {
		return nil, &notFoundError{}
	}
	ds.ApplyQueriesFunc = func(
		ctx context.Context, authorID uint, queries []*fleet.Query, queriesToDiscardResults map[uint]struct{},
	) error {
		appliedQueries = queries
		return nil
	}

	// Labels
	existingLabels := []*fleet.LabelSpec{
		{
			ID:                  1,
			Name:                "a",
			Description:         "A global label",
			LabelMembershipType: fleet.LabelMembershipTypeManual,
			Hosts:               []string{"host2", "host3"},
		},
		{
			ID:                  3,
			Name:                "c",
			Description:         "A label that should be deleted",
			LabelMembershipType: fleet.LabelMembershipTypeDynamic,
			Query:               "SELECT 1 from osquery_info",
		},
	}
	ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
		return existingLabels, nil
	}
	ds.LabelFunc = testing_utils.LabelsByID(existingLabels...)
	ds.ApplyLabelSpecsWithAuthorFunc = func(ctx context.Context, specs []*fleet.LabelSpec, authorID *uint) (err error) {
		appliedLabelSpecs = specs
		return nil
	}
	ds.DeleteLabelFunc = testing_utils.RecordDeletedLabelNames(ds, &deletedLabels)
	ds.LabelsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]*fleet.Label, error) {
		return map[string]*fleet.Label{
			"a": {ID: 1, Name: "a"},
			"b": {ID: 2, Name: "b"},
		}, nil
	}

	// App config
	appConfigSaved := false
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		if appConfigSaved {
			// Return the config persisted earlier in the same GitOps run, as the real
			// datastore would: profile validation re-reads the app config after
			// org_settings has enabled Windows MDM.
			config := *savedAppConfig
			return &config, nil
		}
		return &fleet.AppConfig{MDM: fleet.MDM{EnabledAndConfigured: true}}, nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
		savedAppConfig = config
		appConfigSaved = true
		return nil
	}
	ds.IsEnrollSecretAvailableFunc = func(ctx context.Context, secret string, isNew bool, teamID *uint) (bool, error) {
		return true, nil
	}
	ds.ApplyEnrollSecretsFunc = func(ctx context.Context, teamID *uint, secrets []*fleet.EnrollSecret) error {
		enrolledSecrets = secrets
		return nil
	}
	ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error {
		return nil
	}
	ds.ExpandEmbeddedSecretsAndUpdatedAtFunc = func(ctx context.Context, document string) (string, *time.Time, error) {
		return document, nil, nil
	}
	ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
		return map[string]uint{"a": 1, "b": 2}, nil
	}

	const (
		fleetServerURL = "https://fleet.example.com"
		orgName        = "GitOps Test"
	)

	for _, useDeprecatedKeys := range []bool{false, true} {
		t.Run(fmt.Sprintf("useDeprecatedKeys=%t", useDeprecatedKeys), func(t *testing.T) {
			// Reset tracking variables.
			appliedScripts = nil
			appliedMacProfiles = nil
			appliedWinProfiles = nil
			appliedPolicySpecs = nil
			appliedQueries = nil
			appliedLabelSpecs = nil
			deletedLabels = nil
			enrolledSecrets = nil
			savedAppConfig = &fleet.AppConfig{}
			appConfigSaved = false
			policyDeleted = false
			queryDeleted = false
			deletedPolicyIDs = nil
			deletedQueryIDs = nil

			basePath := "./testdata/gitops/global_config_no_paths"
			path := basePath
			if useDeprecatedKeys {
				path += "_deprecated_keys"
			}
			path += ".yml"

			t.Setenv("FLEET_SERVER_URL", fleetServerURL)
			t.Setenv("ORG_NAME", orgName)
			t.Setenv("SOFTWARE_INSTALLER_URL", fleetServerURL)
			t.Setenv("FLEET_ENABLE_LOG_TOPICS", "deprecated-field-names")

			// Dry run w/ top-level labels key
			logs := runAppForTest(t, []string{"gitops", "-f", path, "--dry-run"})
			if useDeprecatedKeys {
				assert.Contains(t, logs, "'queries' is deprecated; use 'reports' instead")
			}
			assert.Equal(t, fleet.AppConfig{}, *savedAppConfig, "AppConfig should be empty")
			assert.Empty(t, enrolledSecrets)
			assert.Empty(t, appliedPolicySpecs)
			assert.Empty(t, appliedQueries)
			assert.Empty(t, appliedScripts)
			assert.Empty(t, appliedMacProfiles)
			assert.Empty(t, appliedWinProfiles)
			assert.Empty(t, appliedLabelSpecs)
			assert.Empty(t, deletedLabels)

			// Real run w/ top-level labels key
			logs = runAppForTest(t, []string{"gitops", "-f", path})
			if useDeprecatedKeys {
				assert.Contains(t, logs, "'queries' is deprecated; use 'reports' instead")
			}
			assert.Equal(t, orgName, savedAppConfig.OrgInfo.OrgName)
			assert.Equal(t, fleetServerURL, savedAppConfig.ServerSettings.ServerURL)
			assert.Contains(t, string(*savedAppConfig.AgentOptions), "distributed_denylist_duration")
			assert.Equal(t, 2000, savedAppConfig.ServerSettings.QueryReportCap)
			assert.Len(t, enrolledSecrets, 2)
			assert.True(t, policyDeleted)
			assert.Equal(t, []uint{policy.ID}, deletedPolicyIDs)
			assert.Len(t, appliedPolicySpecs, 5)
			assert.Len(t, appliedPolicySpecs[0].LabelsIncludeAny, 1)
			assert.Empty(t, appliedPolicySpecs[0].LabelsExcludeAny)
			assert.Equal(t, "a", appliedPolicySpecs[0].LabelsIncludeAny[0])
			assert.Empty(t, appliedPolicySpecs[1].LabelsIncludeAny)
			assert.Len(t, appliedPolicySpecs[1].LabelsExcludeAny, 1)
			assert.Equal(t, "b", appliedPolicySpecs[1].LabelsExcludeAny[0])

			assert.True(t, queryDeleted)
			assert.Equal(t, []uint{query.ID}, deletedQueryIDs)
			assert.Len(t, appliedQueries, 3)
			assert.Len(t, appliedQueries[0].LabelsIncludeAny, 2)
			assert.Contains(t, []string{appliedQueries[0].LabelsIncludeAny[0].LabelName, appliedQueries[0].LabelsIncludeAny[1].LabelName}, "a")
			assert.Contains(t, []string{appliedQueries[0].LabelsIncludeAny[0].LabelName, appliedQueries[0].LabelsIncludeAny[1].LabelName}, "b")
			assert.Len(t, appliedScripts, 1)
			assert.Len(t, appliedMacProfiles, 1)
			assert.Len(t, appliedWinProfiles, 1)
			require.Len(t, savedAppConfig.Integrations.GoogleCalendar, 1)
			assert.Equal(t, "service@example.com", savedAppConfig.Integrations.GoogleCalendar[0].ApiKey.Values["client_email"])
			assert.True(t, savedAppConfig.ActivityExpirySettings.ActivityExpiryEnabled)
			assert.Equal(t, 60, savedAppConfig.ActivityExpirySettings.ActivityExpiryWindow)
			assert.True(t, savedAppConfig.ServerSettings.AIFeaturesDisabled)
			assert.True(t, savedAppConfig.WebhookSettings.ActivitiesWebhook.Enable)
			assert.Equal(t, "https://activities_webhook_url", savedAppConfig.WebhookSettings.ActivitiesWebhook.DestinationURL)
			require.Len(t, appliedLabelSpecs, 3)
			assert.Len(t, deletedLabels, 1)
			// Label "d" is a manual label without hosts key — Hosts should be nil (preserve membership).
			var labelD *fleet.LabelSpec
			for _, l := range appliedLabelSpecs {
				if l.Name == "d" {
					labelD = l
					break
				}
			}
			require.NotNil(t, labelD, "label d should be in applied specs")
			assert.Nil(t, labelD.Hosts, "omitting hosts key should result in nil Hosts (preserve membership)")
		})
	}
}

func TestGitOpsFullTeam(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}

	// mdm test configuration must be set so that activating windows MDM works.
	testCert, testKey, err := apple_mdm.NewSCEPCACertKey()
	require.NoError(t, err)
	testCertPEM := tokenpki.PEMCertificate(testCert.Raw)
	testKeyPEM := tokenpki.PEMRSAPrivateKey(testKey)
	fleetCfg := config.TestConfig()
	config.SetTestMDMConfig(t, &fleetCfg, testCertPEM, testKeyPEM, "../../../server/service/testdata")

	// License is not needed because we are not using any premium features in our config.
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:          license,
			MDMStorage:       new(mdmmock.MDMAppleStore),
			MDMPusher:        testing_utils.MockPusher{},
			FleetConfig:      &fleetCfg,
			NoCacheDatastore: true,
			KeyValueStore:    testing_utils.NewMemKeyValueStore(),
		},
	)

	setupEmptyGitOpsMocks(ds)

	appConfig := fleet.AppConfig{
		// During dry run, the global calendar integration setting may not be set
		MDM: fleet.MDM{
			EnabledAndConfigured:        true,
			WindowsEnabledAndConfigured: true,
		},
	}
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &appConfig, nil
	}

	// Tracking variables for mock side effects, reset between subtests.
	var appliedScripts []*fleet.Script
	var appliedMacProfiles []*fleet.MDMAppleConfigProfile
	var appliedWinProfiles []*fleet.MDMWindowsConfigProfile
	var appliedPolicySpecs []*fleet.PolicySpec
	var appliedQueries []*fleet.Query
	var appliedSoftwareInstallers []*fleet.UploadSoftwareInstallerPayload
	var enrolledSecrets []*fleet.EnrollSecret
	var savedTeam *fleet.Team
	var policyDeleted bool
	var queryDeleted bool
	var deletedPolicyIDs []uint
	var deletedQueryIDs []uint

	ds.BatchSetScriptsFunc = func(ctx context.Context, tmID *uint, scripts []*fleet.Script) ([]fleet.ScriptResponse, error) {
		appliedScripts = scripts
		var scriptResponses []fleet.ScriptResponse
		for _, script := range scripts {
			scriptResponses = append(scriptResponses, fleet.ScriptResponse{
				ID:     script.ID,
				Name:   script.Name,
				TeamID: script.TeamID,
			})
		}
		return scriptResponses, nil
	}
	ds.GetMDMProfileChecksumsFunc = func(ctx context.Context, teamID uint) (*fleet.MDMProfileChecksums, error) {
		return &fleet.MDMProfileChecksums{}, nil
	}
	ds.BatchSetMDMProfilesFunc = func(
		ctx context.Context, tmID *uint, macProfiles []*fleet.MDMAppleConfigProfile, winProfiles []*fleet.MDMWindowsConfigProfile, macDecls []*fleet.MDMAppleDeclaration, androidProfiles []*fleet.MDMAndroidConfigProfile, vars []fleet.MDMProfileIdentifierFleetVariables,
	) (updates fleet.MDMProfilesUpdates, err error) {
		appliedMacProfiles = macProfiles
		appliedWinProfiles = winProfiles
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.NewJobFunc = func(ctx context.Context, job *fleet.Job) (*fleet.Job, error) {
		return job, nil
	}
	ds.NewMDMAppleConfigProfileFunc = func(ctx context.Context, profile fleet.MDMAppleConfigProfile, vars []fleet.FleetVarName) (*fleet.MDMAppleConfigProfile, error) {
		return &profile, nil
	}
	ds.NewMDMAppleDeclarationFunc = func(ctx context.Context, declaration *fleet.MDMAppleDeclaration, usesFleetVars []fleet.FleetVarName) (*fleet.MDMAppleDeclaration, error) {
		return declaration, nil
	}
	ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
		return map[string]uint{fleet.BuiltinLabelMacOS14Plus: 1}, nil
	}
	ds.SetOrUpdateMDMAppleDeclarationFunc = func(ctx context.Context, declaration *fleet.MDMAppleDeclaration, usesFleetVars []fleet.FleetVarName, activationAction fleet.MDMAppleActivationAction) (*fleet.MDMAppleDeclaration, error) {
		declaration.DeclarationUUID = uuid.NewString()
		return declaration, nil
	}

	// Mock DefaultTeamConfig functions for No Team webhook settings
	setupDefaultTeamConfigMocks(ds)

	// Team
	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		if name == "Conflict" {
			return &fleet.Team{}, nil
		}
		if savedTeam != nil && savedTeam.Name == name {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	ds.TeamConflictsWithNameFunc = func(ctx context.Context, name string, excludeID uint) (*fleet.Team, error) {
		// Simulate a pre-existing "Conflict" team so renaming into it
		// triggers the 409 path. excludeID is the current team's id and
		// wouldn't match the Conflict team anyway.
		if strings.EqualFold(name, "Conflict") {
			return &fleet.Team{ID: 999, Name: "Conflict"}, nil
		}
		return nil, nil
	}
	ds.TeamByFilenameFunc = func(ctx context.Context, filename string) (*fleet.Team, error) {
		if savedTeam != nil && *savedTeam.Filename == filename {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	ds.TeamWithExtrasFunc = func(ctx context.Context, tid uint) (*fleet.Team, error) {
		if savedTeam != nil && tid == savedTeam.ID {
			return savedTeam, nil
		}
		return nil, nil
	}
	ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
		if savedTeam != nil && tid == savedTeam.ID {
			return savedTeam.ToTeamLite(), nil
		}
		return nil, nil
	}
	ds.IsEnrollSecretAvailableFunc = func(ctx context.Context, secret string, isNew bool, teamID *uint) (bool, error) {
		return true, nil
	}
	const teamID = uint(123)
	ds.NewTeamFunc = func(ctx context.Context, newTeam *fleet.Team) (*fleet.Team, error) {
		newTeam.ID = teamID
		savedTeam = newTeam
		enrolledSecrets = newTeam.Secrets
		return newTeam, nil
	}
	ds.SaveTeamFunc = func(ctx context.Context, team *fleet.Team) (*fleet.Team, error) {
		require.Equal(t, teamID, team.ID, "unexpected team ID when saving team")
		savedTeam = team
		return team, nil
	}
	ds.GetTeamsWithInstallerByHashFunc = func(ctx context.Context, sha256, url string) (map[uint][]*fleet.ExistingSoftwareInstaller, error) {
		return map[uint][]*fleet.ExistingSoftwareInstaller{}, nil
	}

	// Policies
	policy := fleet.Policy{}
	policy.ID = 1
	policy.Name = "Policy to delete"
	policy.TeamID = ptr.Uint(teamID)
	ds.ListTeamPoliciesFunc = func(
		ctx context.Context, teamID uint, opts fleet.ListOptions, iopts fleet.ListOptions, automationType fleet.PolicyAutomationType, platform string,
	) (teamPolicies []*fleet.Policy, inheritedPolicies []*fleet.Policy, err error) {
		if teamID != 0 {
			return []*fleet.Policy{&policy}, nil, nil
		}
		return nil, nil, nil
	}
	ds.PoliciesByIDFunc = func(ctx context.Context, ids []uint) (map[uint]*fleet.Policy, error) {
		if slices.Contains(ids, 1) {
			return map[uint]*fleet.Policy{1: &policy}, nil
		}
		return nil, nil
	}
	ds.DeleteTeamPoliciesFunc = func(ctx context.Context, tid uint, IDs []uint) ([]uint, error) {
		require.Equal(t, teamID, tid, "unexpected team ID when deleting policies")
		policyDeleted = true
		deletedPolicyIDs = IDs
		return IDs, nil
	}
	ds.ApplyPolicySpecsFunc = func(ctx context.Context, authorID uint, specs []*fleet.PolicySpec) error {
		appliedPolicySpecs = specs
		return nil
	}
	ds.ExpandEmbeddedSecretsAndUpdatedAtFunc = func(ctx context.Context, document string) (string, *time.Time, error) {
		return document, nil, nil
	}
	ds.SetSetupExperienceScriptFunc = func(ctx context.Context, script *fleet.Script) (bool, error) {
		return true, nil
	}
	ds.InsertMDMAppleBootstrapPackageFunc = func(ctx context.Context, bp *fleet.MDMAppleBootstrapPackage, pkgStore fleet.MDMBootstrapPackageStore) error {
		return nil
	}

	// Queries
	query := fleet.Query{}
	query.ID = 1
	query.TeamID = ptr.Uint(teamID)
	query.Name = "Query to delete"
	ds.ListQueriesFunc = func(ctx context.Context, opts fleet.ListQueryOptions) ([]*fleet.Query, int, int, *fleet.PaginationMetadata, error) {
		return []*fleet.Query{&query}, 1, 0, nil, nil
	}
	ds.DeleteQueriesFunc = func(ctx context.Context, ids []uint) (uint, error) {
		queryDeleted = true
		deletedQueryIDs = ids
		return 1, nil
	}
	ds.QueryFunc = func(ctx context.Context, id uint) (*fleet.Query, error) {
		if id == query.ID {
			return &query, nil
		}
		return nil, nil
	}
	ds.QueryByNameFunc = func(ctx context.Context, teamID *uint, name string) (*fleet.Query, error) {
		return nil, &notFoundError{}
	}
	ds.ApplyQueriesFunc = func(
		ctx context.Context, authorID uint, queries []*fleet.Query, queriesToDiscardResults map[uint]struct{},
	) error {
		appliedQueries = queries
		return nil
	}

	testing_utils.AddLabelMocks(ds)

	ds.BatchSetSoftwareInstallersFunc = func(ctx context.Context, teamID *uint, installers []*fleet.UploadSoftwareInstallerPayload) ([]uint, error) {
		if teamID != nil && *teamID != 0 {
			appliedSoftwareInstallers = installers
		}
		return nil, nil
	}
	ds.GetABMTokenOrgNamesAssociatedByDefaultTeamsFunc = func(ctx context.Context, teamID *uint) ([]string, error) {
		return nil, nil
	}
	ds.GetVPPTokenByTeamIDFunc = func(ctx context.Context, teamID *uint) (*fleet.VPPTokenDB, error) {
		return nil, nil
	}

	testing_utils.StartSoftwareInstallerServer(t)

	for _, useDeprecatedKeys := range []bool{false, true} {
		t.Run(fmt.Sprintf("useDeprecatedKeys=%t", useDeprecatedKeys), func(t *testing.T) {
			// Reset tracking variables.
			appliedScripts = nil
			appliedMacProfiles = nil
			appliedWinProfiles = nil
			appliedPolicySpecs = nil
			appliedQueries = nil
			appliedSoftwareInstallers = nil
			enrolledSecrets = nil
			savedTeam = nil
			policyDeleted = false
			queryDeleted = false
			deletedPolicyIDs = nil
			deletedQueryIDs = nil
			ds.SetSetupExperienceScriptFuncInvoked = false
			ds.InsertMDMAppleBootstrapPackageFuncInvoked = false

			basePath := "team_config_no_paths"
			if useDeprecatedKeys {
				basePath += "_deprecated_keys"
			}
			const baseDir = "./testdata/gitops/"
			gitopsFile := baseDir + basePath + ".yml"

			t.Setenv("TEST_TEAM_NAME", teamName)
			t.Setenv("ENABLE_DISK_ENCRYPTION", "true")
			t.Setenv("WINDOWS_REQUIRE_BITLOCKER_PIN", "true")
			t.Setenv("FLEET_ENABLE_LOG_TOPICS", "deprecated-field-names")

			// Dry run
			logs := runAppForTest(t, []string{"gitops", "-f", gitopsFile, "--dry-run"})
			if useDeprecatedKeys {
				assert.Contains(t, logs, "'queries' is deprecated; use 'reports' instead")
			}
			assert.Nil(t, savedTeam)
			assert.Empty(t, enrolledSecrets)
			assert.Empty(t, appliedPolicySpecs)
			assert.Empty(t, appliedQueries)
			assert.Empty(t, appliedScripts)
			assert.Empty(t, appliedMacProfiles)
			assert.Empty(t, appliedWinProfiles)
			assert.Empty(t, appliedSoftwareInstallers)

			// Real run
			// Setting global calendar config
			appConfig.Integrations = fleet.Integrations{
				GoogleCalendar: []*fleet.GoogleCalendarIntegration{{}},
			}
			logs = runAppForTest(t, []string{"gitops", "-f", gitopsFile})
			if useDeprecatedKeys {
				assert.Contains(t, logs, "'queries' is deprecated; use 'reports' instead")
			}
			require.NotNil(t, savedTeam)
			assert.Equal(t, teamName, savedTeam.Name)
			assert.Contains(t, string(*savedTeam.Config.AgentOptions), "distributed_denylist_duration")
			assert.True(t, savedTeam.Config.Features.EnableHostUsers)
			assert.Equal(t, 30, savedTeam.Config.HostExpirySettings.HostExpiryWindow)
			assert.True(t, savedTeam.Config.MDM.EnableDiskEncryption)
			assert.True(t, savedTeam.Config.MDM.RequireBitLockerPIN)
			assert.Len(t, enrolledSecrets, 2)
			assert.True(t, policyDeleted)
			assert.Equal(t, []uint{policy.ID}, deletedPolicyIDs)
			assert.Len(t, appliedPolicySpecs, 5)
			assert.True(t, queryDeleted)
			assert.Equal(t, []uint{query.ID}, deletedQueryIDs)
			assert.Len(t, appliedQueries, 3)
			assert.Len(t, appliedScripts, 1)
			assert.Len(t, appliedMacProfiles, 1)
			assert.Len(t, appliedWinProfiles, 1)
			assert.True(t, savedTeam.Config.WebhookSettings.HostStatusWebhook.Enable)
			assert.Equal(t, "https://example.com/host_status_webhook", savedTeam.Config.WebhookSettings.HostStatusWebhook.DestinationURL)
			require.NotNil(t, savedTeam.Config.Integrations.GoogleCalendar)
			assert.True(t, savedTeam.Config.Integrations.GoogleCalendar.Enable)
			assert.False(t, savedTeam.Config.MDM.MacOSSetup.EnableReleaseDeviceManually.Value)
			assert.False(t, savedTeam.Config.MDM.MacOSSetup.ManualAgentInstall.Value)
			assert.True(t, savedTeam.Config.MDM.MacOSSetup.MacOSEnableBootstrapPackageDuringManualEnrollment)
			assert.True(t, savedTeam.Config.MDM.MacOSSetup.MacOSEnableBootstrapPackageDuringMigration)
			assert.True(t, ds.SetSetupExperienceScriptFuncInvoked)
			assert.True(t, ds.InsertMDMAppleBootstrapPackageFuncInvoked)
			assert.Equal(t, basePath+".yml", *savedTeam.Filename)
			require.Len(t, appliedSoftwareInstallers, 2)
			packageID := `'ruby'`
			uninstallScriptProcessed := strings.ReplaceAll(file.GetUninstallScript("deb"), "$PACKAGE_ID", packageID)
			assert.ElementsMatch(t, []string{fmt.Sprintf("echo 'uninstall' %s\n", packageID), uninstallScriptProcessed},
				[]string{appliedSoftwareInstallers[0].UninstallScript, appliedSoftwareInstallers[1].UninstallScript})

			// Change disk encryption settings
			t.Setenv("ENABLE_DISK_ENCRYPTION", "false")
			t.Setenv("WINDOWS_REQUIRE_BITLOCKER_PIN", "false")
			_ = runAppForTest(t, []string{"gitops", "-f", gitopsFile, "--dry-run"})
			_ = runAppForTest(t, []string{"gitops", "-f", gitopsFile})
			require.NotNil(t, savedTeam)
			assert.False(t, savedTeam.Config.MDM.EnableDiskEncryption)
			assert.False(t, savedTeam.Config.MDM.RequireBitLockerPIN)

			// Change team name
			newTeamName := "New Team Name"
			t.Setenv("TEST_TEAM_NAME", newTeamName)
			_ = runAppForTest(t, []string{"gitops", "-f", gitopsFile, "--dry-run"})
			_ = runAppForTest(t, []string{"gitops", "-f", gitopsFile})
			require.NotNil(t, savedTeam)
			assert.Equal(t, newTeamName, savedTeam.Name)
			assert.Equal(t, basePath+".yml", *savedTeam.Filename)

			// Try to change team name again, but this time the new name conflicts with an existing team
			t.Setenv("TEST_TEAM_NAME", "Conflict")
			_, err := runAppNoChecks([]string{"gitops", "-f", gitopsFile, "--dry-run"})
			require.ErrorContains(t, err, `"Conflict" is too similar to the fleet name "Conflict". Please try another name.`)
			_, err = runAppNoChecks([]string{"gitops", "-f", gitopsFile})
			require.ErrorContains(t, err, `"Conflict" is too similar to the fleet name "Conflict". Please try another name.`)

			// Now clear the settings
			t.Setenv("TEST_TEAM_NAME", newTeamName)
			tmpFile, err := os.CreateTemp(t.TempDir(), "*.yml")
			require.NoError(t, err)
			secret := "TestSecret"
			t.Setenv("TEST_SECRET", secret)

			_, err = tmpFile.WriteString(
				`
controls:
queries:
policies:
agent_options:
name: ${TEST_TEAM_NAME}
settings:
  secrets:
   - secret: ${TEST_SECRET}
software:
`,
			)
			require.NoError(t, err)

			// Dry run
			savedTeam = nil
			_ = runAppForTest(t, []string{"gitops", "-f", tmpFile.Name(), "--dry-run"})
			assert.Nil(t, savedTeam)

			// Real run
			_ = runAppForTest(t, []string{"gitops", "-f", tmpFile.Name()})
			require.NotNil(t, savedTeam)
			assert.Equal(t, newTeamName, savedTeam.Name)
			require.Len(t, enrolledSecrets, 1)
			assert.Equal(t, secret, enrolledSecrets[0].Secret)
			assert.False(t, savedTeam.Config.WebhookSettings.HostStatusWebhook.Enable)
			assert.Empty(t, savedTeam.Config.WebhookSettings.HostStatusWebhook.DestinationURL)
			assert.NotNil(t, savedTeam.Config.Integrations.GoogleCalendar)
			assert.False(t, savedTeam.Config.Integrations.GoogleCalendar.Enable)
			assert.Empty(t, savedTeam.Config.Integrations.GoogleCalendar)
			assert.Empty(t, savedTeam.Config.MDM.MacOSUpdates.Deadline.Value)
			assert.Empty(t, savedTeam.Config.MDM.MacOSUpdates.MinimumVersion.Value)
			assert.False(t, savedTeam.Config.MDM.MacOSUpdates.UpdateNewHosts.Value)
			assert.False(t, savedTeam.Config.MDM.EnableDiskEncryption)
			assert.Equal(t, filepath.Base(tmpFile.Name()), *savedTeam.Filename)
		})
	}
}

type mobileSyncCounter struct{ calls atomic.Int32 }

func (*mobileSyncCounter) Name() string { return string(fleet.CronMicrosoftConditionalAccess) }
func (*mobileSyncCounter) Start()       {}
func (c *mobileSyncCounter) Trigger(context.Context) (*fleet.CronStats, bool, error) {
	c.calls.Add(1)
	return nil, true, nil
}

func TestGitOpsBasicGlobalAndTeam(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	syncs := &mobileSyncCounter{}
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:       license,
			KeyValueStore: testing_utils.NewMemKeyValueStore(),
			StartCronSchedules: []service.TestNewScheduleFunc{
				func(context.Context, fleet.Datastore) fleet.NewCronScheduleFunc {
					return func() (fleet.CronSchedule, error) { return syncs, nil }
				},
			},
		},
	)
	setupEmptyGitOpsMocks(ds)
	ds.ConditionalAccessMicrosoftGetFunc = func(context.Context) (*fleet.ConditionalAccessMicrosoftIntegration, error) {
		return &fleet.ConditionalAccessMicrosoftIntegration{SetupDone: true}, nil
	}

	// Mock appConfig
	savedAppConfig := &fleet.AppConfig{}
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		appConfig := savedAppConfig.Copy()
		// The team file adds App Store apps, which need Apple MDM.
		appConfig.MDM.EnabledAndConfigured = true
		return appConfig, nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
		savedAppConfig = config
		return nil
	}

	const (
		fleetServerURL = "https://fleet.example.com"
		orgName        = "GitOps Test"
		secret         = "TestSecret"
	)
	var enrolledSecrets []*fleet.EnrollSecret
	var enrolledTeamSecrets []*fleet.EnrollSecret
	var savedTeam *fleet.Team
	team := &fleet.Team{
		ID:        1,
		CreatedAt: time.Now(),
		Name:      teamName,
	}

	ds.ApplyEnrollSecretsFunc = func(ctx context.Context, teamID *uint, secrets []*fleet.EnrollSecret) error {
		if teamID == nil {
			enrolledSecrets = secrets
		} else {
			enrolledTeamSecrets = secrets
		}
		return nil
	}
	ds.GetMDMProfileChecksumsFunc = func(ctx context.Context, teamID uint) (*fleet.MDMProfileChecksums, error) {
		return &fleet.MDMProfileChecksums{}, nil
	}
	ds.BatchSetMDMProfilesFunc = func(
		ctx context.Context, tmID *uint, macProfiles []*fleet.MDMAppleConfigProfile, winProfiles []*fleet.MDMWindowsConfigProfile,
		macDecls []*fleet.MDMAppleDeclaration, androidProfiles []*fleet.MDMAndroidConfigProfile, vars []fleet.MDMProfileIdentifierFleetVariables,
	) (updates fleet.MDMProfilesUpdates, err error) {
		assert.Empty(t, macProfiles)
		assert.Empty(t, winProfiles)
		assert.Empty(t, macDecls)
		assert.Empty(t, androidProfiles)
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.BatchSetScriptsFunc = func(ctx context.Context, tmID *uint, scripts []*fleet.Script) ([]fleet.ScriptResponse, error) {
		assert.Empty(t, scripts)
		return []fleet.ScriptResponse{}, nil
	}
	ds.BulkSetPendingMDMHostProfilesFunc = func(
		ctx context.Context, hostIDs []uint, teamIDs []uint, profileUUIDs []string, hostUUIDs []string,
	) (updates fleet.MDMProfilesUpdates, err error) {
		assert.Empty(t, profileUUIDs)
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
		require.ElementsMatch(t, names, []string{fleet.BuiltinLabelMacOS14Plus})
		return map[string]uint{fleet.BuiltinLabelMacOS14Plus: 1}, nil
	}
	ds.ListGlobalPoliciesFunc = func(ctx context.Context, opts fleet.ListOptions, platform string) ([]*fleet.Policy, error) {
		return nil, nil
	}
	ds.ListTeamPoliciesFunc = func(
		ctx context.Context, teamID uint, opts fleet.ListOptions, iopts fleet.ListOptions, automationType fleet.PolicyAutomationType, platform string,
	) (teamPolicies []*fleet.Policy, inheritedPolicies []*fleet.Policy, err error) {
		return nil, nil, nil
	}
	ds.ListTeamsFunc = func(ctx context.Context, filter fleet.TeamFilter, opt fleet.ListOptions) ([]*fleet.Team, error) {
		if savedTeam != nil {
			return []*fleet.Team{savedTeam}, nil
		}
		return nil, nil
	}
	// Mock DefaultTeamConfig functions for No Team webhook settings

	ds.NewJobFunc = func(ctx context.Context, job *fleet.Job) (*fleet.Job, error) {
		job.ID = 1
		return job, nil
	}
	// Track default team config for team 0
	defaultTeamConfig := &fleet.TeamConfig{}

	ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
		if tid == 0 {
			// Return a mock team 0 with the default config
			return &fleet.TeamLite{
				ID:     0,
				Name:   fleet.DisplayNameNoTeam,
				Config: defaultTeamConfig.ToLite(),
			}, nil
		}
		if tid == team.ID {
			return savedTeam.ToTeamLite(), nil
		}
		return nil, nil
	}
	ds.TeamWithExtrasFunc = func(ctx context.Context, tid uint) (*fleet.Team, error) {
		if tid == team.ID {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}

	ds.DefaultTeamConfigFunc = func(ctx context.Context) (*fleet.TeamConfig, error) {
		return defaultTeamConfig, nil
	}

	ds.SaveDefaultTeamConfigFunc = func(ctx context.Context, config *fleet.TeamConfig) error {
		defaultTeamConfig = config
		return nil
	}
	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		if name == teamName && savedTeam != nil {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	ds.TeamByFilenameFunc = func(ctx context.Context, filename string) (*fleet.Team, error) {
		if savedTeam != nil && *savedTeam.Filename == filename {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	ds.NewTeamFunc = func(ctx context.Context, newTeam *fleet.Team) (*fleet.Team, error) {
		newTeam.ID = team.ID
		savedTeam = newTeam
		enrolledTeamSecrets = newTeam.Secrets
		return newTeam, nil
	}
	ds.SaveTeamFunc = func(ctx context.Context, team *fleet.Team) (*fleet.Team, error) {
		savedTeam = team
		return team, nil
	}
	vppToken := &fleet.VPPTokenDB{ //nolint:gosec // G101 not a real token
		ID:          1,
		Location:    "Foobar",
		RenewDate:   time.Now().Add(24 * 365 * time.Hour),
		Token:       "vpp-token",
		CountryCode: "us",
	}
	vppToken2 := &fleet.VPPTokenDB{ //nolint:gosec // G101 not a real token
		Location:    "Gadzooks",
		RenewDate:   time.Now().Add(24 * 365 * time.Hour),
		Token:       "vpp-token2",
		CountryCode: "us",
	}
	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
		// Copies, since callers reset Teams on the returned tokens.
		tok, tok2 := *vppToken, *vppToken2
		if savedTeam != nil {
			tok.Teams = []fleet.TeamTuple{{ID: savedTeam.ID, Name: savedTeam.Name}}
		}
		return []*fleet.VPPTokenDB{&tok, &tok2}, nil
	}
	ds.GetAssignedVPPAppsFunc = func(ctx context.Context, teamID *uint) (map[fleet.VPPAppID]fleet.VPPAppTeam, error) {
		return map[fleet.VPPAppID]fleet.VPPAppTeam{}, nil
	}

	ds.TeamsSummaryFunc = func(ctx context.Context) ([]*fleet.TeamSummary, error) {
		var teamsSummary []*fleet.TeamSummary
		if savedTeam != nil {
			teamsSummary = append(teamsSummary, &fleet.TeamSummary{
				ID:          savedTeam.ID,
				Name:        savedTeam.Name,
				Description: savedTeam.Description,
			})
		}
		return teamsSummary, nil
	}

	ds.GetVPPTokenByTeamIDFunc = func(ctx context.Context, teamID *uint) (*fleet.VPPTokenDB, error) {
		if teamID != nil && *teamID == savedTeam.ID {
			return vppToken, nil
		}
		return nil, &notFoundError{}
	}

	ds.UpdateVPPTokenTeamsFunc = func(ctx context.Context, id uint, teams []uint) (*fleet.VPPTokenDB, error) {
		return vppToken, nil
	}
	ds.GetSoftwareCategoryNameToIDMapFunc = func(ctx context.Context, teamID uint, names []string) (map[string]uint, error) {
		return map[string]uint{}, nil
	}
	ds.GetABMTokenOrgNamesAssociatedByDefaultTeamsFunc = func(ctx context.Context, teamID *uint) ([]string, error) {
		return nil, nil
	}
	testing_utils.StartAndServeVPPServer(t)

	globalFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)

	t.Setenv("FLEET_SERVER_URL", fleetServerURL)
	t.Setenv("ORG_NAME", orgName)
	t.Setenv("TEST_TEAM_NAME", teamName)
	t.Setenv("TEST_SECRET", secret)

	_, err = globalFile.WriteString(
		`
controls:
queries:
policies:
agent_options:
org_settings:
  integrations:
    entra_conditional_access:
      enable_ios_ipados: true
      require_additional_checks: true
  server_settings:
    server_url: $FLEET_SERVER_URL
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: ${ORG_NAME}
  mdm:
    volume_purchasing_program:
    - location: Foobar
      fleets:
      - "${TEST_TEAM_NAME}"
    - location: Gadzooks
      fleets:
      - "${TEST_TEAM_NAME}"
  secrets:
    - secret: globalSecret
software:
`,
	)
	require.NoError(t, err)

	teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)

	_, err = teamFile.WriteString(
		`
controls:
queries:
policies:
agent_options:
name: ${TEST_TEAM_NAME}
settings:
  secrets:
    - secret: ${TEST_SECRET}
software:
  app_store_apps:
    - app_store_id: '1'
`,
	)
	require.NoError(t, err)

	teamFileDupSecret, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = teamFileDupSecret.WriteString(
		`
controls:
queries:
policies:
agent_options:
name: ${TEST_TEAM_NAME}
settings:
  secrets:
    - secret: ${TEST_SECRET}
    - secret: globalSecret
software:
`,
	)
	require.NoError(t, err)

	// Files out of order
	_, err = runAppNoChecks([]string{"gitops", "-f", teamFile.Name(), "-f", globalFile.Name(), "--dry-run"})
	require.NoError(t, err)

	// No global file, only team file
	_, err = runAppNoChecks([]string{"gitops", "-f", teamFile.Name(), "--dry-run"})
	require.NoError(t, err)

	// Global file specified multiple times
	_, err = runAppNoChecks([]string{"gitops", "-f", globalFile.Name(), "-f", teamFile.Name(), "-f", globalFile.Name(), "--dry-run"})
	require.Error(t, err)
	fmt.Printf("err.Error(): %v\n", err.Error())
	assert.Contains(t, err.Error(), "only one global config file may be provided")

	// Duplicate secret
	_, err = runAppNoChecks([]string{"gitops", "-f", globalFile.Name(), "-f", teamFileDupSecret.Name(), "--dry-run"})
	require.Error(t, err)
	assert.ErrorContains(t, err, "duplicate enroll secret found")

	ds.GetVPPTokenByTeamIDFuncInvoked = false

	// Dry run
	_ = runAppForTest(t, []string{"gitops", "-f", globalFile.Name(), "-f", teamFile.Name(), "--dry-run"})
	assert.Equal(t, fleet.AppConfig{}, *savedAppConfig, "AppConfig should be empty")

	// Dry run should not attempt to get the VPP token when applying VPP apps (it may not exist).
	require.False(t, ds.GetVPPTokenByTeamIDFuncInvoked)
	ds.ListTeamsFuncInvoked = false

	// Dry run, deleting other teams
	savedAppConfig = &fleet.AppConfig{}
	_ = runAppForTest(t, []string{"gitops", "-f", globalFile.Name(), "-f", teamFile.Name(), "--dry-run", "--delete-other-fleets"})
	assert.Equal(t, fleet.AppConfig{}, *savedAppConfig, "AppConfig should be empty")
	assert.True(t, ds.ListTeamsFuncInvoked)

	// Real run
	require.Zero(t, syncs.calls.Load(), "dry runs must not trigger mobile sync")
	_ = runAppForTest(t, []string{"gitops", "-f", globalFile.Name(), "-f", teamFile.Name()})
	require.Equal(t, int32(1), syncs.calls.Load(), "only global settings trigger mobile sync")
	assert.Equal(t, orgName, savedAppConfig.OrgInfo.OrgName)
	assert.Equal(t, fleetServerURL, savedAppConfig.ServerSettings.ServerURL)
	assert.Len(t, enrolledSecrets, 1)
	require.NotNil(t, savedTeam)
	assert.Equal(t, teamName, savedTeam.Name)
	require.Equal(t, fleet.EntraConditionalAccessSettings{EnableIOSIPadOS: true, RequireAdditionalChecks: true}, savedAppConfig.Integrations.EntraConditionalAccess)
	require.Len(t, enrolledTeamSecrets, 1)
	assert.Equal(t, secret, enrolledTeamSecrets[0].Secret)

	// Dry run again (after team was created by real run)
	ds.GetAssignedVPPAppsFuncInvoked = false
	_ = runAppForTest(t, []string{"gitops", "-f", globalFile.Name(), "-f", teamFile.Name(), "--dry-run"})
	// Dry run should resolve each app's VPP token for the existing team, so a missing token errors to the user.
	require.True(t, ds.GetAssignedVPPAppsFuncInvoked)

	// Now, set  up a team to delete
	teamToDeleteID := uint(999)
	teamToDelete := &fleet.Team{
		ID:        teamToDeleteID,
		CreatedAt: time.Now(),
		Name:      "Team to delete",
	}
	ds.ListTeamsFuncInvoked = false
	ds.ListTeamsFunc = func(ctx context.Context, filter fleet.TeamFilter, opt fleet.ListOptions) ([]*fleet.Team, error) {
		return []*fleet.Team{teamToDelete, team}, nil
	}
	ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
		switch tid {
		case team.ID:
			return team.ToTeamLite(), nil
		case teamToDeleteID:
			return teamToDelete.ToTeamLite(), nil
		case 0:
			return &fleet.TeamLite{}, nil
		}
		assert.Fail(t, fmt.Sprintf("unexpected team ID %d", tid))
		return teamToDelete.ToTeamLite(), nil
	}
	ds.DeleteTeamFunc = func(ctx context.Context, tid uint) error {
		assert.Equal(t, teamToDeleteID, tid)
		return nil
	}
	// Real run, deleting other teams
	_ = runAppForTest(t, []string{"gitops", "-f", globalFile.Name(), "-f", teamFile.Name(), "--delete-other-fleets"})
	require.Equal(t, int32(1), syncs.calls.Load(), "unchanged settings should not trigger a sync")
	assert.True(t, ds.ListTeamsFuncInvoked)
	assert.True(t, ds.DeleteTeamFuncInvoked)
}

func TestGitOpsBasicGlobalAndNoTeam(t *testing.T) {
	// Cannot run t.Parallel() because runServerWithMockedDS sets the FLEET_SERVER_ADDRESS
	// environment variable.

	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:       license,
			KeyValueStore: testing_utils.NewMemKeyValueStore(),
		},
	)
	setupEmptyGitOpsMocks(ds)

	// Mock Apple GDMF API (required for validating OS update minimum version settings)
	mdmtest.StartNewAppleGDMFTestServer(t)

	// Mock appConfig
	savedAppConfig := &fleet.AppConfig{}
	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
		savedAppConfig = config
		return nil
	}
	const (
		fleetServerURL = "https://fleet.example.com"
		orgName        = "GitOps Test"
		secret         = "TestSecret"
	)
	var enrolledSecrets []*fleet.EnrollSecret
	var enrolledTeamSecrets []*fleet.EnrollSecret
	var savedTeam *fleet.Team
	team := &fleet.Team{
		ID:        1,
		CreatedAt: time.Now(),
		Name:      teamName,
	}

	ds.ApplyEnrollSecretsFunc = func(ctx context.Context, teamID *uint, secrets []*fleet.EnrollSecret) error {
		if teamID == nil {
			enrolledSecrets = secrets
		} else {
			enrolledTeamSecrets = secrets
		}
		return nil
	}
	ds.GetMDMProfileChecksumsFunc = func(ctx context.Context, teamID uint) (*fleet.MDMProfileChecksums, error) {
		return &fleet.MDMProfileChecksums{}, nil
	}
	ds.BatchSetMDMProfilesFunc = func(
		ctx context.Context, tmID *uint, macProfiles []*fleet.MDMAppleConfigProfile, winProfiles []*fleet.MDMWindowsConfigProfile,
		macDecls []*fleet.MDMAppleDeclaration, androidProfiles []*fleet.MDMAndroidConfigProfile, vars []fleet.MDMProfileIdentifierFleetVariables,
	) (updates fleet.MDMProfilesUpdates, err error) {
		assert.Empty(t, macProfiles)
		assert.Empty(t, winProfiles)
		assert.Empty(t, macDecls)
		assert.Empty(t, androidProfiles)
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.BatchSetScriptsFunc = func(ctx context.Context, tmID *uint, scripts []*fleet.Script) ([]fleet.ScriptResponse, error) {
		assert.Empty(t, scripts)
		return []fleet.ScriptResponse{}, nil
	}
	ds.BulkSetPendingMDMHostProfilesFunc = func(
		ctx context.Context, hostIDs []uint, teamIDs []uint, profileUUIDs []string, hostUUIDs []string,
	) (updates fleet.MDMProfilesUpdates, err error) {
		assert.Empty(t, profileUUIDs)
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
		require.ElementsMatch(t, names, []string{fleet.BuiltinLabelMacOS14Plus})
		return map[string]uint{fleet.BuiltinLabelMacOS14Plus: 1}, nil
	}
	ds.ListGlobalPoliciesFunc = func(ctx context.Context, opts fleet.ListOptions, platform string) ([]*fleet.Policy, error) {
		return nil, nil
	}
	ds.ListTeamPoliciesFunc = func(
		ctx context.Context, teamID uint, opts fleet.ListOptions, iopts fleet.ListOptions, automationType fleet.PolicyAutomationType, platform string,
	) (teamPolicies []*fleet.Policy, inheritedPolicies []*fleet.Policy, err error) {
		return nil, nil, nil
	}
	ds.NewJobFunc = func(ctx context.Context, job *fleet.Job) (*fleet.Job, error) {
		job.ID = 1
		return job, nil
	}
	// Track default team config for team 0
	defaultTeamConfig := &fleet.TeamConfig{}

	ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
		if tid == 0 {
			// Return a mock team 0 with the default config
			return &fleet.TeamLite{
				ID:     0,
				Name:   fleet.DisplayNameNoTeam,
				Config: defaultTeamConfig.ToLite(),
			}, nil
		}
		if tid == team.ID {
			return savedTeam.ToTeamLite(), nil
		}
		return nil, nil
	}

	ds.DefaultTeamConfigFunc = func(ctx context.Context) (*fleet.TeamConfig, error) {
		return defaultTeamConfig, nil
	}

	ds.SaveDefaultTeamConfigFunc = func(ctx context.Context, config *fleet.TeamConfig) error {
		defaultTeamConfig = config
		return nil
	}
	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		if name == teamName && savedTeam != nil {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	ds.TeamByFilenameFunc = func(ctx context.Context, filename string) (*fleet.Team, error) {
		if savedTeam != nil && *savedTeam.Filename == filename {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	ds.NewTeamFunc = func(ctx context.Context, newTeam *fleet.Team) (*fleet.Team, error) {
		newTeam.ID = team.ID
		savedTeam = newTeam
		enrolledTeamSecrets = newTeam.Secrets
		return newTeam, nil
	}
	ds.SaveTeamFunc = func(ctx context.Context, team *fleet.Team) (*fleet.Team, error) {
		savedTeam = team
		return team, nil
	}
	globalFileBasic := createGlobalFileBasic(t, fleetServerURL, orgName)

	teamFileBasic := createTeamFileBasic(t, secret)

	// We cannot use os.CreateTemp because the filename must be exactly "unassigned.yml"
	noTeamFilePath := filepath.Join(t.TempDir(), "unassigned.yml")
	noTeamFileBasic, err := os.Create(noTeamFilePath)
	require.NoError(t, err)
	_, err = noTeamFileBasic.WriteString(`
controls:
policies:
name: Unassigned
software:
`)
	require.NoError(t, err)

	t.Run("global defines software -- should fail", func(t *testing.T) {
		globalFileWithSoftware, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = globalFileWithSoftware.WriteString(
			fmt.Sprintf(
				`
controls:
queries:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: %s
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: %s
  secrets:
    - secret: globalSecret
software:
  packages:
    - url: https://example.com
`, fleetServerURL, orgName,
			),
		)
		require.NoError(t, err)

		// Dry run, global defines software, should fail.
		_, err = runAppNoChecks([]string{
			"gitops", "-f", globalFileWithSoftware.Name(), "-f", teamFileBasic.Name(), "-f",
			noTeamFileBasic.Name(),
			"--dry-run",
		})
		require.Error(t, err)
		assert.ErrorContains(t, err, "'software' cannot be set on global file")
		// Real run, global defines software, should fail.
		_, err = runAppNoChecks([]string{
			"gitops", "-f", globalFileWithSoftware.Name(), "-f", teamFileBasic.Name(), "-f",
			noTeamFileBasic.Name(),
		})
		require.Error(t, err)
		assert.ErrorContains(t, err, "'software' cannot be set on global file")
	})

	t.Run("both global and unassigned.yml define controls -- should fail", func(t *testing.T) {
		globalFileWithControls := createGlobalFileWithControls(t, fleetServerURL, orgName)

		noTeamFilePathWithControls := filepath.Join(t.TempDir(), "unassigned.yml")
		noTeamFileWithControls, err := os.Create(noTeamFilePathWithControls)
		require.NoError(t, err)
		_, err = noTeamFileWithControls.WriteString(`
controls:
  ipados_updates:
    deadline: "2023-03-03"
    minimum_version: "17.6.1"
policies:
name: Unassigned
software:
`)
		require.NoError(t, err)

		// Dry run, both global and unassigned.yml define controls.
		_, err = runAppNoChecks([]string{
			"gitops", "-f", globalFileWithControls.Name(), "-f", teamFileBasic.Name(), "-f",
			noTeamFileWithControls.Name(), "--dry-run",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "'controls' cannot be set on both global config and on unassigned.yml")
		// Real run, both global and unassigned.yml define controls.
		_, err = runAppNoChecks([]string{
			"gitops", "-f", globalFileWithControls.Name(), "-f", teamFileBasic.Name(), "-f",
			noTeamFileWithControls.Name(),
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "'controls' cannot be set on both global config and on unassigned.yml")
	})

	t.Run("unassigned.yml defines policy with calendar events enabled -- should fail", func(t *testing.T) {
		globalFileWithControls := createGlobalFileWithControls(t, fleetServerURL, orgName)

		noTeamFilePathPoliciesCalendarPath := filepath.Join(t.TempDir(), "unassigned.yml")
		noTeamFilePathPoliciesCalendar, err := os.Create(noTeamFilePathPoliciesCalendarPath)
		require.NoError(t, err)
		_, err = noTeamFilePathPoliciesCalendar.WriteString(`
controls:
policies:
  - name: Foobar
    query: SELECT 1 FROM osquery_info WHERE start_time < 0;
    calendar_events_enabled: true
name: Unassigned
software:
`)
		require.NoError(t, err)

		// Dry run, both global and unassigned.yml defines policy with calendar events enabled.
		_, err = runAppNoChecks([]string{
			"gitops", "-f", globalFileWithControls.Name(), "-f", teamFileBasic.Name(), "-f",
			noTeamFilePathPoliciesCalendar.Name(), "--dry-run",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "calendar events are not supported on policies included in `unassigned.yml`: \"Foobar\"", err.Error())
		// Real run, both global and unassigned.yml define controls.
		_, err = runAppNoChecks([]string{
			"gitops", "-f", globalFileWithControls.Name(), "-f", teamFileBasic.Name(), "-f",
			noTeamFilePathPoliciesCalendar.Name(),
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "calendar events are not supported on policies included in `unassigned.yml`: \"Foobar\"", err.Error())
	})

	t.Run("global and unassigned.yml DO NOT define controls -- should fail", func(t *testing.T) {
		globalFileWithoutControlsAndSoftwareKeys := createGlobalFileWithoutControlsAndSoftwareKeys(t, fleetServerURL, orgName)

		noTeamFilePathWithoutControls := filepath.Join(t.TempDir(), "unassigned.yml")
		noTeamFileWithoutControls, err := os.Create(noTeamFilePathWithoutControls)
		require.NoError(t, err)
		_, err = noTeamFileWithoutControls.WriteString(`
policies:
name: Unassigned
software:
`)
		require.NoError(t, err)

		// Dry run.
		_, err = runAppNoChecks([]string{
			"gitops", "-f", globalFileWithoutControlsAndSoftwareKeys.Name(), "-f", teamFileBasic.Name(), "-f",
			noTeamFileWithoutControls.Name(), "--dry-run",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must be set on global config or unassigned.yml", err.Error())

		// Real run
		_, err = runAppNoChecks([]string{
			"gitops", "-f", globalFileWithoutControlsAndSoftwareKeys.Name(), "-f", teamFileBasic.Name(), "-f",
			noTeamFileWithoutControls.Name(),
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must be set on global config or unassigned.yml", err.Error())
	})

	t.Run("global DOES NOT define controls -- should fail", func(t *testing.T) {
		globalFileWithoutControlsAndSoftwareKeys := createGlobalFileWithoutControlsAndSoftwareKeys(t, fleetServerURL, orgName)

		// Dry run.
		_, err = runAppNoChecks([]string{
			"gitops", "-f", globalFileWithoutControlsAndSoftwareKeys.Name(), "--dry-run",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must be set on global config or unassigned.yml", err.Error())

		// Real run
		_, err = runAppNoChecks([]string{
			"gitops", "-f", globalFileWithoutControlsAndSoftwareKeys.Name(),
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must be set on global config or unassigned.yml", err.Error())
	})

	t.Run("unassigned provided without global -- should fail", func(t *testing.T) {
		noTeamFilePathWithoutControls := filepath.Join(t.TempDir(), "unassigned.yml")
		noTeamFileWithoutControls, err := os.Create(noTeamFilePathWithoutControls)
		require.NoError(t, err)
		_, err = noTeamFileWithoutControls.WriteString(`
policies:
name: Unassigned
software:
`)
		require.NoError(t, err)

		// Dry run
		_, err = runAppNoChecks([]string{
			"gitops", "-f", teamFileBasic.Name(), "-f",
			noTeamFileWithoutControls.Name(), "--dry-run",
		})
		require.Error(t, err)
		assert.True(t, strings.Contains(err.Error(), "global config must be provided alongside unassigned.yml"), err.Error())

		// Real run
		_, err = runAppNoChecks([]string{
			"gitops", "-f", teamFileBasic.Name(), "-f",
			noTeamFileWithoutControls.Name(),
		})
		require.Error(t, err)
		assert.True(t, strings.Contains(err.Error(), "global config must be provided alongside unassigned.yml"), err.Error())
	})

	t.Run("controls only defined in unassigned.yml", func(t *testing.T) {
		savedAppConfig = &fleet.AppConfig{}

		globalFileWithoutControlsAndSoftwareKeys := createGlobalFileWithoutControlsAndSoftwareKeys(t, fleetServerURL, orgName)

		// Dry run, global file without controls and software keys.
		_ = runAppForTest(t,
			[]string{
				"gitops", "-f", globalFileWithoutControlsAndSoftwareKeys.Name(), "-f", teamFileBasic.Name(), "-f",
				noTeamFileBasic.Name(),
				"--dry-run",
			})
		assert.Equal(t, fleet.AppConfig{}, *savedAppConfig, "AppConfig should be empty")

		// Real run, global file without controls and software keys.
		_ = runAppForTest(t,
			[]string{
				"gitops", "-f", globalFileWithoutControlsAndSoftwareKeys.Name(), "-f", teamFileBasic.Name(), "-f",
				noTeamFileBasic.Name(),
			})
		assert.Equal(t, orgName, savedAppConfig.OrgInfo.OrgName)
		assert.Equal(t, fleetServerURL, savedAppConfig.ServerSettings.ServerURL)
		assert.Len(t, enrolledSecrets, 1)
		require.NotNil(t, savedTeam)
		assert.Equal(t, teamName, savedTeam.Name)
		require.Len(t, enrolledTeamSecrets, 1)
		assert.Equal(t, secret, enrolledTeamSecrets[0].Secret)
	})

	t.Run("basic global and unassigned.yml", func(t *testing.T) {
		savedAppConfig = &fleet.AppConfig{}
		// Dry run
		_ = runAppForTest(t,
			[]string{"gitops", "-f", globalFileBasic.Name(), "-f", teamFileBasic.Name(), "-f", noTeamFileBasic.Name(), "--dry-run"})
		assert.Equal(t, fleet.AppConfig{}, *savedAppConfig, "AppConfig should be empty")
		// Real run
		_ = runAppForTest(t, []string{"gitops", "-f", globalFileBasic.Name(), "-f", teamFileBasic.Name(), "-f", noTeamFileBasic.Name()})
		assert.Equal(t, orgName, savedAppConfig.OrgInfo.OrgName)
		assert.Equal(t, fleetServerURL, savedAppConfig.ServerSettings.ServerURL)
		assert.Len(t, enrolledSecrets, 1)
		require.NotNil(t, savedTeam)
		assert.Equal(t, teamName, savedTeam.Name)
		require.Len(t, enrolledTeamSecrets, 1)
		assert.Equal(t, secret, enrolledTeamSecrets[0].Secret)
	})
}

// TestGitOpsDDMAssetsNotAppliedOnFreeTier verifies that applying a GitOps
// config that manages Apple DDM assets never calls the premium-only assets
// batch endpoint on Fleet Free.
func TestGitOpsDDMAssetsNotAppliedOnFreeTier(t *testing.T) {
	// Cannot run t.Parallel() because runServerWithMockedDS sets environment variables.

	server, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:       &fleet.LicenseInfo{Tier: fleet.TierFree},
			KeyValueStore: testing_utils.NewMemKeyValueStore(),
		},
	)
	setupEmptyGitOpsMocks(ds)

	// "No team" apply reads/writes the default team config and looks up team 0.
	defaultTeamConfig := &fleet.TeamConfig{}
	ds.DefaultTeamConfigFunc = func(ctx context.Context) (*fleet.TeamConfig, error) {
		return defaultTeamConfig, nil
	}
	ds.SaveDefaultTeamConfigFunc = func(ctx context.Context, config *fleet.TeamConfig) error {
		defaultTeamConfig = config
		return nil
	}
	ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
		return &fleet.TeamLite{ID: 0, Name: fleet.DisplayNameNoTeam, Config: defaultTeamConfig.ToLite()}, nil
	}
	ds.NewJobFunc = func(ctx context.Context, job *fleet.Job) (*fleet.Job, error) {
		job.ID = 1
		return job, nil
	}

	// Count requests reaching the premium-only DDM assets batch endpoint.
	var assetsBatchCalls atomic.Int32
	base := server.Config.Handler
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/fleet/assets/batch") {
			assetsBatchCalls.Add(1)
		}
		base.ServeHTTP(w, r)
	})

	const (
		fleetServerURL = "https://fleet.example.com"
		orgName        = "GitOps Test"
	)

	// A global config that manages apple_settings and declares a DDM asset. A
	// non-empty asset set forces the client down the (premium-gated) apply path.
	dir := t.TempDir()
	assetPath := filepath.Join(dir, "asset.json")
	require.NoError(t, os.WriteFile(assetPath, []byte(`{
  "Type": "com.apple.asset.credential.userpassword",
  "Identifier": "com.fleetdm.asset.example",
  "Payload": {"UserName": "admin"}
}`), 0o600))

	globalFilePath := filepath.Join(dir, "global.yml")
	require.NoError(t, os.WriteFile(globalFilePath, fmt.Appendf(nil, `
controls:
  apple_settings:
    assets:
      - path: ./asset.json
queries:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: %s
  org_info:
    contact_url: https://example.com/contact
    org_name: %s
  secrets:
software:
`, fleetServerURL, orgName), 0o600))

	_, err := runAppNoChecks([]string{"gitops", "-f", globalFilePath})
	require.NoError(t, err, "free-tier GitOps with DDM assets must succeed; a non-zero call count means the premium-only batch endpoint was hit")
	assert.Zero(t, assetsBatchCalls.Load(), "DDM assets batch endpoint must never be called on Fleet Free")
}

func createTeamFileBasic(t *testing.T, secret string) *os.File {
	teamFileBasic, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = teamFileBasic.WriteString(
		fmt.Sprintf(`
controls:
queries:
policies:
agent_options:
name: %s
settings:
  secrets:
    - secret: %s
software:
`, teamName, secret),
	)
	require.NoError(t, err)
	return teamFileBasic
}

func createGlobalFileBasic(t *testing.T, fleetServerURL string, orgName string) *os.File {
	globalFileBasic, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFileBasic.WriteString(
		fmt.Sprintf(
			`
controls:
queries:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: %s
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: %s
  secrets:
    - secret: globalSecret
software:
`, fleetServerURL, orgName,
		),
	)
	require.NoError(t, err)
	return globalFileBasic
}

func createGlobalFileWithoutControlsAndSoftwareKeys(t *testing.T, fleetServerURL string, orgName string) *os.File {
	globalFileWithoutControlsAndSoftwareKeys, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFileWithoutControlsAndSoftwareKeys.WriteString(
		fmt.Sprintf(
			`
queries:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: %s
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: %s
  secrets:
    - secret: globalSecret
`, fleetServerURL, orgName,
		),
	)
	require.NoError(t, err)
	return globalFileWithoutControlsAndSoftwareKeys
}

func createGlobalFileWithControls(t *testing.T, fleetServerURL string, orgName string) *os.File {
	globalFileWithControls, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFileWithControls.WriteString(
		fmt.Sprintf(
			`
controls:
  ios_updates:
    deadline: "2022-02-02"
    minimum_version: "17.6"
queries:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: %s
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: %s
  secrets:
    - secret: globalSecret
software:
`, fleetServerURL, orgName,
		),
	)
	require.NoError(t, err)
	return globalFileWithControls
}

func TestGitOpsFullGlobalAndTeam(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables
	// mdm test configuration must be set so that activating windows MDM works.
	ds, savedAppConfigPtr, savedTeams := testing_utils.SetupFullGitOpsPremiumServer(t)
	testing_utils.StartSoftwareInstallerServer(t)

	var enrolledSecrets []*fleet.EnrollSecret
	var enrolledTeamSecrets []*fleet.EnrollSecret
	var appliedPolicySpecs []*fleet.PolicySpec
	var appliedQueries []*fleet.Query

	ds.ApplyEnrollSecretsFunc = func(ctx context.Context, teamID *uint, secrets []*fleet.EnrollSecret) error {
		if teamID == nil {
			enrolledSecrets = secrets
		} else {
			enrolledTeamSecrets = secrets
		}
		return nil
	}
	ds.ApplyPolicySpecsFunc = func(ctx context.Context, authorID uint, specs []*fleet.PolicySpec) error {
		appliedPolicySpecs = specs
		return nil
	}
	ds.ApplyQueriesFunc = func(
		ctx context.Context, authorID uint, queries []*fleet.Query, queriesToDiscardResults map[uint]struct{},
	) error {
		appliedQueries = queries
		return nil
	}
	ds.NewTeamFunc = func(ctx context.Context, team *fleet.Team) (*fleet.Team, error) {
		team.ID = 1
		enrolledTeamSecrets = team.Secrets
		savedTeams[team.Name] = &team
		return team, nil
	}

	ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error {
		return nil
	}

	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
		return []*fleet.VPPTokenDB{}, nil
	}

	ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
		return []*fleet.ABMToken{}, nil
	}
	ds.GetABMTokenCountFunc = func(ctx context.Context) (int, error) {
		return 0, nil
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
	ds.DeleteIconsAssociatedWithTitlesWithoutInstallersFunc = func(ctx context.Context, teamID uint) error {
		return nil
	}
	ds.SetAsideLabelsFunc = func(ctx context.Context, notOnTeamID *uint, labels []fleet.LabelToMove, user fleet.User) error {
		return nil
	}
	ds.ListAppleDDMAssetsFunc = func(ctx context.Context, teamID *uint) ([]*fleet.DDMAsset, error) {
		return nil, nil
	}

	apnsCert, apnsKey, err := mysqltest.GenerateTestCertBytes(mdmtesting.NewTestMDMAppleCertTemplate())
	require.NoError(t, err)
	crt, key, err := apple_mdm.NewSCEPCACertKey()
	require.NoError(t, err)
	scepCert := tokenpki.PEMCertificate(crt.Raw)
	scepKey := tokenpki.PEMRSAPrivateKey(key)

	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName,
		_ sqlx.QueryerContext,
	) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return map[fleet.MDMAssetName]fleet.MDMConfigAsset{
			fleet.MDMAssetCACert:   {Value: scepCert},
			fleet.MDMAssetCAKey:    {Value: scepKey},
			fleet.MDMAssetAPNSKey:  {Value: apnsKey},
			fleet.MDMAssetAPNSCert: {Value: apnsCert},
		}, nil
	}

	ds.SetTeamVPPAppsFunc = func(ctx context.Context, teamID *uint, adamIDs []fleet.VPPAppTeam, _ map[string]uint) (bool, error) {
		return false, nil
	}
	ds.BatchInsertVPPAppsFunc = func(ctx context.Context, apps []*fleet.VPPApp) error {
		return nil
	}
	ds.ListSoftwareAutoUpdateSchedulesFunc = func(ctx context.Context, teamID uint, source string, optionalFilter ...fleet.SoftwareAutoUpdateScheduleFilter) ([]fleet.SoftwareAutoUpdateSchedule, error) {
		return []fleet.SoftwareAutoUpdateSchedule{}, nil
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

	ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
		return []*fleet.CertificateTemplateResponseSummary{}, &fleet.PaginationMetadata{}, nil
	}

	ds.ListCertificateAuthoritiesFunc = func(ctx context.Context) ([]*fleet.CertificateAuthoritySummary, error) {
		return nil, nil
	}

	for _, useDeprecatedKeys := range []bool{false, true} {
		t.Run(fmt.Sprintf("useDeprecatedKeys=%t", useDeprecatedKeys), func(t *testing.T) {
			// Reset tracking variables.
			enrolledSecrets = nil
			enrolledTeamSecrets = nil
			appliedPolicySpecs = nil
			appliedQueries = nil
			ds.SaveAppConfigFuncInvoked = false
			for name := range savedTeams {
				delete(savedTeams, name)
			}

			globalBasePath := "./testdata/gitops/global_config_no_paths"
			teamBasePath := "./testdata/gitops/team_config_no_paths"
			if useDeprecatedKeys {
				globalBasePath += "_deprecated_keys"
				teamBasePath += "_deprecated_keys"
			}
			globalFile := globalBasePath + ".yml"
			teamFile := teamBasePath + ".yml"

			t.Setenv("ENABLE_DISK_ENCRYPTION", "true")
			t.Setenv("WINDOWS_REQUIRE_BITLOCKER_PIN", "true")
			t.Setenv("FLEET_ENABLE_LOG_TOPICS", "deprecated-field-names")

			const flagName = "--delete-other-fleets"

			// Dry run
			logs := runAppForTest(t, []string{"gitops", "-f", globalFile, "-f", teamFile, "--dry-run", flagName})
			if useDeprecatedKeys {
				assert.Contains(t, logs, "'queries' is deprecated; use 'reports' instead")
				assert.Contains(t, logs, "'queries' is deprecated; use 'reports' instead")
			}
			assert.False(t, ds.SaveAppConfigFuncInvoked)
			assert.Empty(t, enrolledSecrets)
			assert.Empty(t, enrolledTeamSecrets)
			assert.Empty(t, appliedPolicySpecs)
			assert.Empty(t, appliedQueries)

			// Real run
			logs = runAppForTest(t, []string{"gitops", "-f", globalFile, "-f", teamFile, flagName})
			if useDeprecatedKeys {
				assert.Contains(t, logs, "'queries' is deprecated; use 'reports' instead")
				assert.Contains(t, logs, "'queries' is deprecated; use 'reports' instead")
			}
			assert.Equal(t, orgName, (*savedAppConfigPtr).OrgInfo.OrgName)
			assert.Equal(t, fleetServerURL, (*savedAppConfigPtr).ServerSettings.ServerURL)
			assert.Len(t, enrolledSecrets, 2)
			require.NotNil(t, *savedTeams[teamName])
			assert.Equal(t, teamName, (*savedTeams[teamName]).Name)
			require.Len(t, enrolledTeamSecrets, 2)
		})
	}

	t.Run("unassigned.yml using relative paths", func(t *testing.T) {
		// Override label mocks to return no existing labels, since these YAML files
		// don't include `labels:` and multi-file deletion would cause dedup errors.
		ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
			return nil, nil
		}

		globalFileBasic := createGlobalFileBasic(t, fleetServerURL, orgName)
		teamFileBasic := createTeamFileBasic(t, teamName)

		noTeamDir := t.TempDir()
		noTeamFile, err := os.Create(filepath.Join(noTeamDir, "unassigned.yml"))
		require.NoError(t, err)
		_, err = noTeamFile.WriteString(`
controls:
  scripts:
    - path: ./script.sh
  windows_mdm_enabled: true
  android_enabled_and_configured: true
  apple_settings:
    configuration_profiles:
    - path: ./config.json
  windows_settings:
    configuration_profiles:
    - path: ./config2.xml
  android_settings:
    configuration_profiles:
    - path: ./config3.json
policies:
name: Unassigned
software:
`)
		require.NoError(t, err)

		ddmFile, err := os.Create(filepath.Join(noTeamDir, "config.json"))
		require.NoError(t, err)
		_, err = ddmFile.WriteString(`
{
    "Type": "com.apple.configuration.passcode.settings",
    "Identifier": "com.fleetdm.config.passcode.settings",
    "Payload": {
        "RequireAlphanumericPasscode": true
    }
}
		`)
		require.NoError(t, err)

		cspFile, err := os.Create(filepath.Join(noTeamDir, "config2.xml"))
		require.NoError(t, err)
		_, err = cspFile.WriteString(`<Replace>bozo</Replace>`)
		require.NoError(t, err)

		androidFile, err := os.Create(filepath.Join(noTeamDir, "config3.json"))
		require.NoError(t, err)
		_, err = androidFile.WriteString(`{"name":"Android profile"}`)
		require.NoError(t, err)

		scriptFile, err := os.Create(filepath.Join(noTeamDir, "script.sh"))
		require.NoError(t, err)
		_, err = scriptFile.WriteString(`echo "Hello, world!"`)
		require.NoError(t, err)

		// Validate that global config is required when running noTeam
		_, err = runAppNoChecks(
			[]string{"gitops", "-f", noTeamFile.Name(), "--dry-run"},
		)
		assert.Error(t, err)

		// Dry run
		ds.SaveAppConfigFuncInvoked = false
		ds.BatchSetScriptsFuncInvoked = false
		_ = runAppForTest(t,
			[]string{"gitops", "-f", globalFileBasic.Name(), "-f", teamFileBasic.Name(), "-f", noTeamFile.Name(), "--dry-run"})
		assert.False(t, ds.SaveAppConfigFuncInvoked)
		assert.False(t, ds.BatchSetScriptsFuncInvoked)

		// Real run
		var noTeamDecls []*fleet.MDMAppleDeclaration
		var noTeamWindows []*fleet.MDMWindowsConfigProfile
		var noTeamAndroid []*fleet.MDMAndroidConfigProfile
		batchSetMDMProfiles := ds.BatchSetMDMProfilesFunc
		t.Cleanup(func() { ds.BatchSetMDMProfilesFunc = batchSetMDMProfiles })
		ds.BatchSetMDMProfilesFunc = func(
			ctx context.Context, tmID *uint, macProfiles []*fleet.MDMAppleConfigProfile, winProfiles []*fleet.MDMWindowsConfigProfile,
			macDecls []*fleet.MDMAppleDeclaration, androidProfiles []*fleet.MDMAndroidConfigProfile, vars []fleet.MDMProfileIdentifierFleetVariables,
		) (fleet.MDMProfilesUpdates, error) {
			if tmID == nil || *tmID == 0 {
				noTeamDecls, noTeamWindows, noTeamAndroid = macDecls, winProfiles, androidProfiles
			}
			return fleet.MDMProfilesUpdates{}, nil
		}
		_ = runAppForTest(t, []string{"gitops", "-f", globalFileBasic.Name(), "-f", teamFileBasic.Name(), "-f", noTeamFile.Name()})
		assert.Equal(t, orgName, (*savedAppConfigPtr).OrgInfo.OrgName)
		assert.Equal(t, fleetServerURL, (*savedAppConfigPtr).ServerSettings.ServerURL)
		// The profiles go to the batch endpoint, read from the paths relative to unassigned.yml.
		require.Len(t, noTeamDecls, 1)
		assert.Equal(t, "config", noTeamDecls[0].Name)
		require.Len(t, noTeamWindows, 1)
		assert.Equal(t, "config2", noTeamWindows[0].Name)
		require.Len(t, noTeamAndroid, 1)
		assert.Equal(t, "config3", noTeamAndroid[0].Name)
		assert.True(t, ds.BatchSetScriptsFuncInvoked)

		// Get applied policies for the team
		teamAppliedPoliceSpecs := make([]*fleet.PolicySpec, 0)
		for _, appliedPolicySpec := range appliedPolicySpecs {
			if appliedPolicySpec.Team == teamName {
				teamAppliedPoliceSpecs = append(teamAppliedPoliceSpecs, appliedPolicySpec)
			}
		}
		assert.Len(t, teamAppliedPoliceSpecs, 5)
		assert.Len(t, teamAppliedPoliceSpecs[0].LabelsIncludeAny, 0)
		assert.Len(t, teamAppliedPoliceSpecs[0].LabelsExcludeAny, 1)
		assert.Equal(t, teamAppliedPoliceSpecs[0].LabelsExcludeAny[0], "a")
		assert.Len(t, teamAppliedPoliceSpecs[1].LabelsIncludeAny, 1)
		assert.Len(t, teamAppliedPoliceSpecs[1].LabelsExcludeAny, 0)
		assert.Equal(t, teamAppliedPoliceSpecs[1].LabelsIncludeAny[0], "b")
	})

	// Reproduces issue #45661: apple_setup_assistant in unassigned.yml uses a
	// relative path that climbs out of fleets/ into a sibling lib/ directory.
	// Before the fix, the path resolved against the global file's baseDir and
	// failed with "no such file or directory".
	t.Run("unassigned.yml with apple_setup_assistant via ../ relative path", func(t *testing.T) {
		ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
			return nil, nil
		}

		tmpDir := t.TempDir()

		// lib/macos/enrollment-profiles/automatic-enrollment.dep.json
		depDir := filepath.Join(tmpDir, "lib", "macos", "enrollment-profiles")
		require.NoError(t, os.MkdirAll(depDir, 0o755))
		depPath := filepath.Join(depDir, "automatic-enrollment.dep.json")
		require.NoError(t, os.WriteFile(depPath, []byte(`{"profile_name":"test"}`), 0o644))

		// fleets/
		fleetsDir := filepath.Join(tmpDir, "fleets")
		require.NoError(t, os.MkdirAll(fleetsDir, 0o755))

		unassignedFile := filepath.Join(fleetsDir, "unassigned.yml")
		require.NoError(t, os.WriteFile(unassignedFile, []byte(`
name: Unassigned
policies:
reports:
agent_options:
controls:
  setup_experience:
    apple_setup_assistant: ../lib/macos/enrollment-profiles/automatic-enrollment.dep.json
software:
`), 0o644))

		workstationsFile := filepath.Join(fleetsDir, "workstations.yml")
		require.NoError(t, os.WriteFile(workstationsFile, []byte(`
name: Workstations
policies:
reports:
agent_options:
controls:
  setup_experience:
    apple_setup_assistant: ../lib/macos/enrollment-profiles/automatic-enrollment.dep.json
settings:
  secrets:
    - secret: workstations-secret
software:
`), 0o644))

		globalFile := filepath.Join(tmpDir, "default.yml")
		require.NoError(t, os.WriteFile(globalFile, []byte(fmt.Sprintf(`
agent_options:
labels:
policies:
reports:
org_settings:
  server_settings:
    server_url: %s
  org_info:
    contact_url: https://example.com/contact
    org_name: %s
  secrets:
    - secret: global-secret
`, fleetServerURL, orgName)), 0o644))

		_, err := runAppNoChecks([]string{"gitops", "-f", globalFile, "-f", unassignedFile, "-f", workstationsFile, "--dry-run"})
		require.NoError(t, err, "gitops should succeed when apple_setup_assistant in unassigned.yml uses a relative path that climbs out of the fleets/ directory")
	})

	// Same-directory layout (default.yml and unassigned.yml side by side, path into
	// a sibling lib/no-team/...). Guards against the double-anchoring regression
	// (generated/generated/...) where the applied no-team control path was joined
	// once at extraction and again at apply.
	t.Run("unassigned.yml with apple_setup_assistant in the same dir as default.yml", func(t *testing.T) {
		ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
			return nil, nil
		}

		tmpDir := t.TempDir()

		depDir := filepath.Join(tmpDir, "lib", "no-team")
		require.NoError(t, os.MkdirAll(depDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(depDir, "macos_enrollment.json"), []byte(`{"profile_name":"test"}`), 0o644))

		noTeamFile := filepath.Join(tmpDir, "unassigned.yml")
		require.NoError(t, os.WriteFile(noTeamFile, []byte(`
name: Unassigned
policies:
reports:
agent_options:
controls:
  setup_experience:
    apple_setup_assistant: lib/no-team/macos_enrollment.json
software:
`), 0o644))

		globalFile := filepath.Join(tmpDir, "default.yml")
		require.NoError(t, os.WriteFile(globalFile, []byte(fmt.Sprintf(`
agent_options:
labels:
policies:
reports:
org_settings:
  server_settings:
    server_url: %s
  org_info:
    contact_url: https://example.com/contact
    org_name: %s
  secrets:
    - secret: global-secret
`, fleetServerURL, orgName)), 0o644))

		_, err := runAppNoChecks([]string{"gitops", "-f", globalFile, "-f", noTeamFile, "--dry-run"})
		require.NoError(t, err, "gitops should succeed when apple_setup_assistant in unassigned.yml lives in the same dir as default.yml")
	})
}

func TestGitOpsUnassignedRelativePathsFromWorkingDir(t *testing.T) {
	// Cannot run t.Parallel(): SetupFullGitOpsPremiumServer sets env vars and we t.Chdir.
	ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
	testing_utils.StartSoftwareInstallerServer(t)
	ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
		return nil, nil
	}

	root := t.TempDir()
	// Layout under a "generated" subdir so the working dir sits one level above it,
	// mirroring running `fleetctl gitops -f generated/fleets/...` from build/.
	fleetsDir := filepath.Join(root, "generated", "fleets")
	require.NoError(t, os.MkdirAll(fleetsDir, 0o755))

	depDir := filepath.Join(root, "generated", "lib", "macos", "enrollment-profiles")
	require.NoError(t, os.MkdirAll(depDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(depDir, "automatic-enrollment.dep.json"), []byte(`{"profile_name":"test"}`), 0o644))

	scriptsDir := filepath.Join(root, "generated", "lib", "unassigned", "scripts")
	require.NoError(t, os.MkdirAll(scriptsDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(scriptsDir, "turn-off-mdm.ps1"), []byte(`Write-Host "hi"`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(scriptsDir, "setup.sh"), []byte("#!/bin/sh\necho hi\n"), 0o644))

	require.NoError(t, os.WriteFile(filepath.Join(fleetsDir, "unassigned.yml"), []byte(`
name: Unassigned
policies:
reports:
agent_options:
controls:
  setup_experience:
    apple_setup_assistant: ../lib/macos/enrollment-profiles/automatic-enrollment.dep.json
    macos_script: ../lib/unassigned/scripts/setup.sh
  scripts:
    - path: ../lib/unassigned/scripts/turn-off-mdm.ps1
software:
`), 0o644))

	require.NoError(t, os.WriteFile(filepath.Join(fleetsDir, "default.yml"), []byte(fmt.Sprintf(`
agent_options:
labels:
policies:
reports:
org_settings:
  server_settings:
    server_url: %s
  org_info:
    contact_url: https://example.com/contact
    org_name: %s
  secrets:
    - secret: global-secret
`, fleetServerURL, orgName)), 0o644))

	// Working dir is the parent of generated/, and -f paths are relative.
	t.Chdir(root)

	_, err := runAppNoChecks([]string{
		"gitops",
		"-f", "generated/fleets/default.yml",
		"-f", "generated/fleets/unassigned.yml",
		"--dry-run",
	})
	require.NoError(t, err, "gitops should resolve unassigned.yml relative paths from fleets/, not double-anchor under the working dir")
}

func TestGitOpsCustomSettings(t *testing.T) {
	cases := []struct {
		file    string
		wantErr string
	}{
		{"testdata/gitops/global_macos_windows_custom_settings_valid.yml", ""},
		{"testdata/gitops/global_macos_custom_settings_valid_deprecated.yml", ""},
		{"testdata/gitops/global_windows_custom_settings_invalid_label_mix.yml", `only one of "labels_include_all" or "labels_include_any" can be included`},
		{"testdata/gitops/global_windows_custom_settings_invalid_label_mix_2.yml", `only one of "labels_include_all" or "labels_include_any" can be included`},
		{"testdata/gitops/global_windows_custom_settings_unknown_label.yml", `Please create the missing labels, or update your settings to not refer to these labels.`},
		{"testdata/gitops/team_macos_windows_custom_settings_valid.yml", ""},
		{"testdata/gitops/team_macos_custom_settings_valid_deprecated.yml", ""},
		{"testdata/gitops/team_macos_windows_custom_settings_invalid_labels_mix.yml", `only one of "labels_include_all", "labels_include_any" or "labels" can be included`},
		{"testdata/gitops/team_macos_windows_custom_settings_invalid_labels_mix_2.yml", `only one of "labels_include_all", "labels_include_any" or "labels" can be included`},
		{"testdata/gitops/team_macos_windows_custom_settings_unknown_label.yml", `Please create the missing labels, or update your settings to not refer to these labels.`},
	}
	for _, c := range cases {
		t.Run(filepath.Base(c.file), func(t *testing.T) {
			ds, appCfgPtr, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
			(*appCfgPtr).MDM.EnabledAndConfigured = true
			(*appCfgPtr).MDM.WindowsEnabledAndConfigured = true
			ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
				return []*fleet.LabelSpec{
					{
						Name:                "A",
						Description:         "A global label",
						LabelMembershipType: fleet.LabelMembershipTypeManual,
						Hosts:               []string{"host2", "host3"},
					},
					{
						Name:                "B",
						Description:         "Another label",
						LabelMembershipType: fleet.LabelMembershipTypeDynamic,
						Query:               "SELECT 1 from osquery_info",
					},
					{
						Name:                "C",
						Description:         "Another nother label",
						LabelMembershipType: fleet.LabelMembershipTypeDynamic,
						Query:               "SELECT 1 from osquery_info",
					},
				}, nil
			}
			labelToIDs := map[string]uint{
				fleet.BuiltinLabelMacOS14Plus: 1,
				"A":                           2,
				"B":                           3,
				"C":                           4,
			}

			ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
				// for this test, recognize labels A, B and C (as well as the built-in macos 14+ one)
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
				// for this test, recognize labels A, B and C (as well as the built-in macos 14+ one)
				ret := make(map[string]*fleet.Label)
				for _, lbl := range names {
					id, ok := labelToIDs[lbl]
					if ok {
						ret[lbl] = &fleet.Label{
							ID:   id,
							Name: lbl,
						}
					}
				}
				return ret, nil
			}
			_, err := runAppNoChecks([]string{"gitops", "-f", c.file})
			if c.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, c.wantErr)
			}
		})
	}
}

func TestGitOpsABM(t *testing.T) {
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
	byodTeam := team("📱🔐 Personal mobile devices")

	// captures the token ID passed to the datastore when a run sets the default
	var lastSetDefaultTokenID *uint

	cases := []struct {
		name             string
		cfgs             []string
		dryRunAssertion  func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error)
		realRunAssertion func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error)
		tokens           []*fleet.ABMToken
	}{
		{
			name: "new key all valid",
			cfgs: []string{
				global(`
                                  apple_business:
                                    - organization_name: Fleet Device Management Inc.
                                      byod_fleet: "📱🔐 Personal mobile devices"
                                      macos_fleet: "💻 Workstations"
                                      ios_fleet: "📱🏢 Company-owned iPhones"
                                      ipados_fleet: "🔳🏢 Company-owned iPads"`),
				workstations,
				iosTeam,
				ipadTeam,
				byodTeam,
			},
			dryRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				assert.NoError(t, err)
				assert.Empty(t, appCfg.MDM.AppleBusinessManager.Value)
				assert.Contains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				assert.NoError(t, err)
				assert.ElementsMatch(
					t,
					appCfg.MDM.AppleBusinessManager.Value,
					[]fleet.MDMAppleABMAssignmentInfo{
						{
							OrganizationName: "Fleet Device Management Inc.",
							MacOSTeam:        "💻 Workstations",
							IOSTeam:          "📱🏢 Company-owned iPhones",
							IpadOSTeam:       "🔳🏢 Company-owned iPads",
							BYODTeam:         "📱🔐 Personal mobile devices",
						},
					},
				)
				assert.Contains(t, out, "[!] gitops succeeded")
			},
		},
		{
			name: "renamed new key all valid",
			cfgs: []string{
				global(`
                                  apple_business:
                                    - organization_name: Fleet Device Management Inc.
                                      byod_fleet: "📱🔐 Personal mobile devices"
                                      macos_fleet: "💻 Workstations"
                                      ios_fleet: "📱🏢 Company-owned iPhones"
                                      ipados_fleet: "🔳🏢 Company-owned iPads"`),
				workstations,
				iosTeam,
				ipadTeam,
				byodTeam,
			},
			dryRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				require.NoError(t, err)
				assert.Empty(t, appCfg.MDM.AppleBusinessManager.Value)
				assert.Contains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				require.NoError(t, err)
				assert.ElementsMatch(
					t,
					appCfg.MDM.AppleBusinessManager.Value,
					[]fleet.MDMAppleABMAssignmentInfo{
						{
							OrganizationName: "Fleet Device Management Inc.",
							BYODTeam:         "📱🔐 Personal mobile devices",
							MacOSTeam:        "💻 Workstations",
							IOSTeam:          "📱🏢 Company-owned iPhones",
							IpadOSTeam:       "🔳🏢 Company-owned iPads",
						},
					},
				)
				assert.Contains(t, out, "[!] gitops succeeded")
			},
		},
		{
			name: "new key multiple elements",
			cfgs: []string{
				global(`
                                  apple_business:
                                    - organization_name: Foo Inc.
                                      byod_fleet: "📱🔐 Personal mobile devices"
                                      macos_fleet: "💻 Workstations"
                                      ios_fleet: "📱🏢 Company-owned iPhones"
                                      ipados_fleet: "🔳🏢 Company-owned iPads"
                                    - organization_name: Fleet Device Management Inc.
                                      byod_fleet: "📱🔐 Personal mobile devices"
                                      macos_fleet: "💻 Workstations"
                                      ios_fleet: "📱🏢 Company-owned iPhones"
                                      ipados_fleet: "🔳🏢 Company-owned iPads"`),
				workstations,
				iosTeam,
				ipadTeam,
				byodTeam,
			},
			dryRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				assert.NoError(t, err)
				assert.Empty(t, appCfg.MDM.AppleBusinessManager.Value)
				assert.Contains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				assert.NoError(t, err)
				assert.ElementsMatch(
					t,
					appCfg.MDM.AppleBusinessManager.Value,
					[]fleet.MDMAppleABMAssignmentInfo{
						{
							OrganizationName: "Fleet Device Management Inc.",
							BYODTeam:         "📱🔐 Personal mobile devices",
							MacOSTeam:        "💻 Workstations",
							IOSTeam:          "📱🏢 Company-owned iPhones",
							IpadOSTeam:       "🔳🏢 Company-owned iPads",
						},
						{
							OrganizationName: "Foo Inc.",
							BYODTeam:         "📱🔐 Personal mobile devices",
							MacOSTeam:        "💻 Workstations",
							IOSTeam:          "📱🏢 Company-owned iPhones",
							IpadOSTeam:       "🔳🏢 Company-owned iPads",
						},
					},
				)
				assert.Contains(t, out, "[!] gitops succeeded")
			},
		},
		{
			name: "using an undefined fleet errors",
			cfgs: []string{
				global(`
                                  apple_business:
                                    - organization_name: Fleet Device Management Inc.
                                      byod_fleet: "📱🔐 Personal mobile devices"
                                      macos_fleet: "💻 Workstations"
                                      ios_fleet: "📱🏢 Company-owned iPhones"
                                      ipados_fleet: "🔳🏢 Company-owned iPads"`),
				workstations,
			},
			dryRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				assert.ErrorContains(t, err, "apple_business fleet \"📱🏢 Company-owned iPhones\" not found in fleet configs")
			},
			realRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				assert.ErrorContains(t, err, "apple_business fleet \"📱🏢 Company-owned iPhones\" not found in fleet configs")
			},
		},
		{
			name: "Unassigned is supported",
			cfgs: []string{
				global(`
                                  apple_business:
                                    - organization_name: Fleet Device Management Inc.
                                      byod_fleet: "Unassigned"
                                      macos_fleet: "Unassigned"
                                      ios_fleet: "Unassigned"
                                      ipados_fleet: "Unassigned"`),
			},
			dryRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				assert.NoError(t, err)
				assert.Empty(t, appCfg.MDM.AppleBusinessManager.Value)
				assert.Contains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				assert.NoError(t, err)
				assert.ElementsMatch(
					t,
					appCfg.MDM.AppleBusinessManager.Value,
					[]fleet.MDMAppleABMAssignmentInfo{
						{
							OrganizationName: "Fleet Device Management Inc.",
							BYODTeam:         "Unassigned",
							MacOSTeam:        "Unassigned",
							IOSTeam:          "Unassigned",
							IpadOSTeam:       "Unassigned",
						},
					},
				)
				assert.Contains(t, out, "[!] gitops succeeded")
			},
		},
		{
			name: "not provided fleets default to Unassigned",
			cfgs: []string{
				global(`
                                  apple_business:
                                    - organization_name: Fleet Device Management Inc.
                                      macos_fleet: "Unassigned"
                                      ios_fleet: ""`),
			},
			dryRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				assert.NoError(t, err)
				assert.Empty(t, appCfg.MDM.AppleBusinessManager.Value)
				assert.Contains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				assert.NoError(t, err)
				assert.ElementsMatch(
					t,
					appCfg.MDM.AppleBusinessManager.Value,
					[]fleet.MDMAppleABMAssignmentInfo{
						{
							OrganizationName: "Fleet Device Management Inc.",
							MacOSTeam:        "Unassigned",
							IOSTeam:          "",
							IpadOSTeam:       "",
							BYODTeam:         "",
						},
					},
				)
				assert.Contains(t, out, "[!] gitops succeeded")
			},
		},
		{
			name: "non existent org name fails",
			cfgs: []string{
				global(`
                                  apple_business:
                                    - organization_name: Does not exist
                                      macos_fleet: "Unassigned"`),
			},
			tokens: []*fleet.ABMToken{{OrganizationName: "Fleet Device Management Inc."}},
			dryRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				assert.ErrorContains(t, err, "token with organization name Does not exist doesn't exist")
				assert.Empty(t, appCfg.MDM.AppleBusinessManager.Value)
				assert.NotContains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				assert.ErrorContains(t, err, "token with organization name Does not exist doesn't exist")
				assert.Empty(t, appCfg.MDM.AppleBusinessManager.Value)
				assert.NotContains(t, out, "[!] gitops dry run succeeded")
			},
		},
		{
			// the yaml spells the org name decomposed (e + combining accent) while
			// the stored token is precomposed; mismatched normalization between the
			// existence check and the fetch used to panic the request
			name: "org name in a different unicode form matches",
			cfgs: []string{
				global(`
                                  apple_business:
                                    - organization_name: "Café Inc."
                                      macos_fleet: "Unassigned"`),
			},
			tokens: []*fleet.ABMToken{{ID: 1, OrganizationName: "Café Inc."}},
			dryRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				require.NoError(t, err)
				assert.Contains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				require.NoError(t, err)
				assert.Contains(t, out, "[!] gitops succeeded")
			},
		},
		{
			name: "default on one token applies",
			cfgs: []string{
				global(`
                                  apple_business:
                                    - organization_name: Fleet Device Management Inc.
                                      macos_fleet: "Unassigned"
                                    - organization_name: Foo Inc.
                                      default: true
                                      macos_fleet: "Unassigned"`),
			},
			tokens: []*fleet.ABMToken{
				{ID: 1, OrganizationName: "Fleet Device Management Inc.", IsDefault: true},
				{ID: 2, OrganizationName: "Foo Inc."},
			},
			dryRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				require.NoError(t, err)
				assert.Empty(t, appCfg.MDM.AppleBusinessManager.Value)
				assert.Nil(t, lastSetDefaultTokenID)
				assert.Contains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				require.NoError(t, err)
				require.NotNil(t, lastSetDefaultTokenID)
				assert.Equal(t, uint(2), *lastSetDefaultTokenID)
				defaults := map[string]bool{}
				for _, e := range appCfg.MDM.AppleBusinessManager.Value {
					defaults[e.OrganizationName] = e.Default
				}
				assert.Equal(t, map[string]bool{"Fleet Device Management Inc.": false, "Foo Inc.": true}, defaults)
				assert.Contains(t, out, "[!] gitops succeeded")
			},
		},
		{
			name: "two defaults fails",
			cfgs: []string{
				global(`
                                  apple_business:
                                    - organization_name: Fleet Device Management Inc.
                                      default: true
                                      macos_fleet: "Unassigned"
                                    - organization_name: Foo Inc.
                                      default: true
                                      macos_fleet: "Unassigned"`),
			},
			tokens: []*fleet.ABMToken{
				{ID: 1, OrganizationName: "Fleet Device Management Inc."},
				{ID: 2, OrganizationName: "Foo Inc."},
			},
			dryRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				require.ErrorContains(t, err, "only one Apple Business (AB) token can be the default")
				assert.Empty(t, appCfg.MDM.AppleBusinessManager.Value)
				assert.Nil(t, lastSetDefaultTokenID)
				assert.NotContains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				require.ErrorContains(t, err, "only one Apple Business (AB) token can be the default")
				assert.Empty(t, appCfg.MDM.AppleBusinessManager.Value)
				assert.Nil(t, lastSetDefaultTokenID)
				assert.NotContains(t, out, "[!] gitops succeeded")
			},
		},
		{
			name: "no default on multiple tokens clears it",
			cfgs: []string{
				global(`
                                  apple_business:
                                    - organization_name: Fleet Device Management Inc.
                                      macos_fleet: "Unassigned"
                                    - organization_name: Foo Inc.
                                      macos_fleet: "Unassigned"`),
			},
			tokens: []*fleet.ABMToken{
				{ID: 1, OrganizationName: "Fleet Device Management Inc.", IsDefault: true},
				{ID: 2, OrganizationName: "Foo Inc."},
			},
			dryRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				require.NoError(t, err)
				assert.Empty(t, appCfg.MDM.AppleBusinessManager.Value)
				assert.False(t, ds.(*mock.Store).ClearABMTokenDefaultFuncInvoked)
				assert.Contains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				require.NoError(t, err)
				assert.True(t, ds.(*mock.Store).ClearABMTokenDefaultFuncInvoked)
				assert.Nil(t, lastSetDefaultTokenID)
				for _, e := range appCfg.MDM.AppleBusinessManager.Value {
					assert.False(t, e.Default, e.OrganizationName)
				}
				assert.Contains(t, out, "[!] gitops succeeded")
			},
		},
		{
			name: "single token with no default key stays default",
			cfgs: []string{
				global(`
                                  apple_business:
                                    - organization_name: Fleet Device Management Inc.
                                      macos_fleet: "Unassigned"`),
			},
			tokens: []*fleet.ABMToken{
				{ID: 1, OrganizationName: "Fleet Device Management Inc.", IsDefault: true},
			},
			dryRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				require.NoError(t, err)
				assert.Empty(t, appCfg.MDM.AppleBusinessManager.Value)
				assert.Contains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, appCfg *fleet.AppConfig, ds fleet.Datastore, out string, err error) {
				require.NoError(t, err)
				assert.Nil(t, lastSetDefaultTokenID)
				assert.False(t, ds.(*mock.Store).ClearABMTokenDefaultFuncInvoked)
				// the stored config reflects that a lone token is always the default
				require.Len(t, appCfg.MDM.AppleBusinessManager.Value, 1)
				assert.True(t, appCfg.MDM.AppleBusinessManager.Value[0].Default)
				assert.Contains(t, out, "[!] gitops succeeded")
			},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			ds, savedAppConfigPtr, savedTeams := testing_utils.SetupFullGitOpsPremiumServer(t)
			// No existing labels — this test doesn't test label behavior.
			ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
				return nil, nil
			}

			ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
				if len(tt.tokens) > 0 {
					return tt.tokens, nil
				}
				return []*fleet.ABMToken{{OrganizationName: "Fleet Device Management Inc."}, {OrganizationName: "Foo Inc."}}, nil
			}
			ds.GetABMTokenCountFunc = func(ctx context.Context) (int, error) {
				return len(tt.tokens), nil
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
			lastSetDefaultTokenID = nil
			ds.SetABMTokenDefaultFunc = func(ctx context.Context, tokenID uint) error {
				lastSetDefaultTokenID = &tokenID
				return nil
			}
			ds.ClearABMTokenDefaultFunc = func(ctx context.Context) error {
				return nil
			}
			ds.DeleteIconsAssociatedWithTitlesWithoutInstallersFunc = func(ctx context.Context, teamID uint) error {
				return nil
			}

			ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
				return []*fleet.CertificateTemplateResponseSummary{}, &fleet.PaginationMetadata{}, nil
			}

			ds.ListCertificateAuthoritiesFunc = func(ctx context.Context) ([]*fleet.CertificateAuthoritySummary, error) {
				return nil, nil
			}
			ds.VerifyAppleConfigProfileScopesDoNotConflictFunc = func(ctx context.Context, cps []*fleet.MDMAppleConfigProfile) error {
				return nil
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
			out, err := runAppNoChecks(append(args, "--dry-run"))
			tt.dryRunAssertion(t, *savedAppConfigPtr, ds, out.String(), err)
			if t.Failed() {
				t.FailNow()
			}

			// Real run
			out, err = runAppNoChecks(args)
			tt.realRunAssertion(t, *savedAppConfigPtr, ds, out.String(), err)

			// Second real run, now that all the teams are saved
			out, err = runAppNoChecks(args)
			tt.realRunAssertion(t, *savedAppConfigPtr, ds, out.String(), err)
		})
	}
}

func TestGitOpsWindowsEnrollment(t *testing.T) {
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

	cases := []struct {
		name              string
		cfgs              []string
		extraArgs         []string
		seedTeamName      string
		seedTeamIsDefault bool
		dryRunAssertion   func(t *testing.T, out string, defaultTeamID *uint, err error)
		realRunAssertion  func(t *testing.T, out string, defaultTeamID *uint, err error)
	}{
		{
			name: "delete-other-fleets cannot delete the default fleet",
			cfgs: []string{
				global(`windows_automatic_enrollment:
      default_fleet: "💻 Workstations"`),
				team("Other team"),
			},
			extraArgs:    []string{"--delete-other-fleets"},
			seedTeamName: "💻 Workstations",
			dryRunAssertion: func(t *testing.T, out string, defaultTeamID *uint, err error) {
				require.ErrorContains(t, err, "windows_automatic_enrollment default_fleet 💻 Workstations cannot be deleted")
			},
			realRunAssertion: func(t *testing.T, out string, defaultTeamID *uint, err error) {
				require.ErrorContains(t, err, "windows_automatic_enrollment default_fleet 💻 Workstations cannot be deleted")
			},
		},
		{
			name: "fleet declared in the same run",
			cfgs: []string{
				global(`windows_automatic_enrollment:
      default_fleet: "💻 Workstations"`),
				workstations,
			},
			dryRunAssertion: func(t *testing.T, out string, defaultTeamID *uint, err error) {
				require.NoError(t, err)
				assert.Nil(t, defaultTeamID, "dry run must not persist the default fleet")
				assert.Contains(t, out, "[!] would apply Windows enrollment default fleet")
				assert.Contains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, out string, defaultTeamID *uint, err error) {
				require.NoError(t, err)
				assert.NotNil(t, defaultTeamID)
				assert.Contains(t, out, "[!] gitops succeeded")
			},
		},
		{
			name: "unknown fleet errors",
			cfgs: []string{
				global(`windows_automatic_enrollment:
      default_fleet: "Ghosts"`),
				workstations,
			},
			dryRunAssertion: func(t *testing.T, out string, defaultTeamID *uint, err error) {
				require.ErrorContains(t, err, `windows_automatic_enrollment default_fleet "Ghosts" not found in fleet configs`)
				assert.Nil(t, defaultTeamID)
			},
			realRunAssertion: func(t *testing.T, out string, defaultTeamID *uint, err error) {
				require.ErrorContains(t, err, `windows_automatic_enrollment default_fleet "Ghosts" not found in fleet configs`)
				assert.Nil(t, defaultTeamID)
			},
		},
		{
			name: "empty value is accepted and clears",
			cfgs: []string{
				global(`windows_automatic_enrollment:
      default_fleet: ""`),
				workstations,
			},
			dryRunAssertion: func(t *testing.T, out string, defaultTeamID *uint, err error) {
				require.NoError(t, err)
				assert.Contains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, out string, defaultTeamID *uint, err error) {
				require.NoError(t, err)
				assert.Nil(t, defaultTeamID)
				assert.Contains(t, out, "[!] gitops succeeded")
			},
		},
		{
			name: "Unassigned is accepted and clears",
			cfgs: []string{
				global(`windows_automatic_enrollment:
      default_fleet: "Unassigned"`),
				workstations,
			},
			seedTeamName:      "Seeded fleet",
			seedTeamIsDefault: true,
			dryRunAssertion: func(t *testing.T, out string, defaultTeamID *uint, err error) {
				require.NoError(t, err)
				assert.NotNil(t, defaultTeamID, "dry run must not clear the default fleet")
				assert.NotContains(t, out, "would apply Windows enrollment default fleet",
					"Unassigned names no fleet, so the apply must not be deferred")
				assert.Contains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, out string, defaultTeamID *uint, err error) {
				require.NoError(t, err)
				assert.Nil(t, defaultTeamID)
				assert.Contains(t, out, "[!] gitops succeeded")
			},
		},
		{
			name: "omitted key is a no-op",
			cfgs: []string{
				global(""),
				workstations,
			},
			dryRunAssertion: func(t *testing.T, out string, defaultTeamID *uint, err error) {
				require.NoError(t, err)
				assert.Contains(t, out, "[!] gitops dry run succeeded")
			},
			realRunAssertion: func(t *testing.T, out string, defaultTeamID *uint, err error) {
				require.NoError(t, err)
				assert.Nil(t, defaultTeamID)
				assert.NotContains(t, out, "applying Windows enrollment default fleet")
				assert.Contains(t, out, "[!] gitops succeeded")
			},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			ds, _, savedTeams := testing_utils.SetupFullGitOpsPremiumServer(t)
			ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
				return nil, nil
			}
			ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
				return []*fleet.ABMToken{}, nil
			}
			ds.GetABMTokenCountFunc = func(ctx context.Context) (int, error) {
				return 0, nil
			}
			ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error {
				return nil
			}
			ds.TeamsSummaryFunc = func(ctx context.Context) ([]*fleet.TeamSummary, error) {
				var res []*fleet.TeamSummary
				for _, tm := range savedTeams {
					res = append(res, &fleet.TeamSummary{Name: (*tm).Name, ID: (*tm).ID})
				}
				return res, nil
			}
			ds.DeleteIconsAssociatedWithTitlesWithoutInstallersFunc = func(ctx context.Context, teamID uint) error {
				return nil
			}
			ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
				return []*fleet.CertificateTemplateResponseSummary{}, &fleet.PaginationMetadata{}, nil
			}
			ds.ListCertificateAuthoritiesFunc = func(ctx context.Context) ([]*fleet.CertificateAuthoritySummary, error) {
				return nil, nil
			}
			ds.VerifyAppleConfigProfileScopesDoNotConflictFunc = func(ctx context.Context, cps []*fleet.MDMAppleConfigProfile) error {
				return nil
			}

			// Track the persisted default fleet, overriding the helper's stateful default so the test can assert on it directly.
			var defaultTeamID *uint

			if tt.seedTeamName != "" {
				seeded := &fleet.Team{ID: 99, Name: tt.seedTeamName}
				savedTeams[tt.seedTeamName] = &seeded
				if tt.seedTeamIsDefault {
					defaultTeamID = &seeded.ID
				}
			}
			ds.GetWindowsEnrollmentDefaultFleetFunc = func(ctx context.Context) (*uint, string, error) {
				if defaultTeamID == nil {
					return nil, "", nil
				}
				for _, tm := range savedTeams {
					if (*tm).ID == *defaultTeamID {
						return defaultTeamID, (*tm).Name, nil
					}
				}
				return nil, "", nil
			}
			ds.SetWindowsEnrollmentDefaultFleetFunc = func(ctx context.Context, teamID *uint) error {
				defaultTeamID = teamID
				return nil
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
			args = append(args, tt.extraArgs...)

			// Dry run
			out, err := runAppNoChecks(append(args, "--dry-run"))
			tt.dryRunAssertion(t, out.String(), defaultTeamID, err)
			if t.Failed() {
				t.FailNow()
			}

			// Real run
			out, err = runAppNoChecks(args)
			tt.realRunAssertion(t, out.String(), defaultTeamID, err)

			// Second real run, now that all the teams are saved
			out, err = runAppNoChecks(args)
			tt.realRunAssertion(t, out.String(), defaultTeamID, err)
		})
	}
}

func TestGitOpsWindowsMigration(t *testing.T) {
	cases := []struct {
		file    string
		wantErr string
		// saved values when the run succeeds
		wantMDM, wantMigration bool
	}{
		// booleans are Windows MDM enabled and Windows migration enabled
		{"testdata/gitops/global_config_windows_migration_true_true.yml", "", true, true},
		{"testdata/gitops/global_config_windows_migration_false_true.yml", "Windows MDM is not enabled", false, false},
		{"testdata/gitops/global_config_windows_migration_true_false.yml", "", true, false},
		{"testdata/gitops/global_config_windows_migration_false_false.yml", "", false, false},
	}
	for _, c := range cases {
		t.Run(filepath.Base(c.file), func(t *testing.T) {
			_, savedAppConfigPtr, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

			_, err := runAppNoChecks([]string{"gitops", "-f", c.file})
			if c.wantErr == "" {
				require.NoError(t, err)
				mdm := (*savedAppConfigPtr).MDM
				require.Equal(t, c.wantMDM, mdm.WindowsEnabledAndConfigured)
				require.Equal(t, c.wantMigration, mdm.WindowsMigrationEnabled)
			} else {
				require.ErrorContains(t, err, c.wantErr)
			}
		})
	}
}

func TestGitOpsPreserveHostActivitiesOnReenrollment(t *testing.T) {
	t.Run("explicit true", func(t *testing.T) {
		_, appConfig, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

		_, err := runAppNoChecks([]string{"gitops", "-f", "testdata/gitops/global_config_preserve_host_activities_true.yml"})
		require.NoError(t, err)
		require.True(t, (*appConfig).ActivityExpirySettings.PreserveHostActivitiesOnReenrollment)
	})

	t.Run("explicit false", func(t *testing.T) {
		_, appConfig, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

		// Seed the AppConfig with true so we can confirm gitops actually flips it.
		(*appConfig).ActivityExpirySettings.PreserveHostActivitiesOnReenrollment = true

		_, err := runAppNoChecks([]string{"gitops", "-f", "testdata/gitops/global_config_preserve_host_activities_false.yml"})
		require.NoError(t, err)
		require.False(t, (*appConfig).ActivityExpirySettings.PreserveHostActivitiesOnReenrollment)
	})

	t.Run("omitted resets to false", func(t *testing.T) {
		_, appConfig, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

		(*appConfig).ActivityExpirySettings.PreserveHostActivitiesOnReenrollment = true

		_, err := runAppNoChecks([]string{"gitops", "-f", "testdata/gitops/global_config_preserve_host_activities_omitted.yml"})
		require.NoError(t, err)
		require.False(t, (*appConfig).ActivityExpirySettings.PreserveHostActivitiesOnReenrollment)
	})
}

func TestGitOpsEnableProfileValidation(t *testing.T) {
	t.Run("omitted sets true", func(t *testing.T) {
		_, appConfig, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
		(*appConfig).MDM.EnableProfileValidation = false

		_, err := runAppNoChecks([]string{"gitops", "-f", "testdata/gitops/global_config_preserve_host_activities_omitted.yml"})
		require.NoError(t, err)
		require.True(t, (*appConfig).MDM.EnableProfileValidation)
	})

	t.Run("explicit false", func(t *testing.T) {
		_, appConfig, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
		(*appConfig).MDM.EnableProfileValidation = true

		_, err := runAppNoChecks([]string{"gitops", "-f", "testdata/gitops/global_config_profile_validation_false.yml"})
		require.NoError(t, err)
		require.False(t, (*appConfig).MDM.EnableProfileValidation)
	})
}

func TestGitOpsOnlyAllowAndroidZeroTouchEnrollment(t *testing.T) {
	t.Run("set in default.yml", func(t *testing.T) {
		_, appConfig, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

		_, err := runAppNoChecks([]string{"gitops", "-f", "testdata/gitops/global_config_android_zero_touch_only_true.yml"})
		require.NoError(t, err)
		require.True(t, (*appConfig).MDM.OnlyAllowAndroidZeroTouchEnrollment)
	})

	t.Run("omitted resets to false", func(t *testing.T) {
		_, appConfig, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
		(*appConfig).MDM.OnlyAllowAndroidZeroTouchEnrollment = true

		_, err := runAppNoChecks([]string{"gitops", "-f", "testdata/gitops/global_config_preserve_host_activities_omitted.yml"})
		require.NoError(t, err)
		require.False(t, (*appConfig).MDM.OnlyAllowAndroidZeroTouchEnrollment)
	})

	t.Run("set in unassigned.yml controls", func(t *testing.T) {
		_, appConfig, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
		globalFile := createGlobalFileWithoutControlsAndSoftwareKeys(t, "https://example.com", "Fleet")

		unassignedPath := filepath.Join(t.TempDir(), "unassigned.yml")
		require.NoError(t, os.WriteFile(unassignedPath, []byte(`
name: Unassigned
controls:
  only_allow_android_zero_touch_enrollment: true
policies:
software:
`), 0o644))

		_, err := runAppNoChecks([]string{"gitops", "-f", globalFile.Name(), "-f", unassignedPath})
		require.NoError(t, err)
		require.True(t, (*appConfig).MDM.OnlyAllowAndroidZeroTouchEnrollment)
	})

	t.Run("rejected in a specific fleet's file", func(t *testing.T) {
		_, appConfig, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

		fleetFile := filepath.Join(t.TempDir(), "workstations.yml")
		require.NoError(t, os.WriteFile(fleetFile, []byte(`
name: Workstations
controls:
  only_allow_android_zero_touch_enrollment: true
reports:
policies:
agent_options:
settings:
  secrets:
    - secret: fleetSecret
software:
`), 0o644))

		_, err := runAppNoChecks([]string{"gitops", "-f", "testdata/gitops/global_config_preserve_host_activities_omitted.yml", "-f", fleetFile})
		require.ErrorContains(t, err, "only_allow_android_zero_touch_enrollment can only be configured in the global configuration, not for a specific fleet")
		require.False(t, (*appConfig).MDM.OnlyAllowAndroidZeroTouchEnrollment)
	})
}

func TestGitOpsGlobalWebhooksDisable(t *testing.T) {
	_, appConfig, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

	webhook := &(*appConfig).WebhookSettings
	webhook.ActivitiesWebhook.Enable = true
	webhook.FailingPoliciesWebhook.Enable = true
	webhook.HostStatusWebhook.Enable = true
	webhook.VulnerabilitiesWebhook.Enable = true

	// Run config with no webooks settings
	_, err := runAppNoChecks([]string{"gitops", "-f", "testdata/gitops/global_config_windows_migration_true_true.yml"})
	require.NoError(t, err)

	webhook = &(*appConfig).WebhookSettings
	require.False(t, webhook.ActivitiesWebhook.Enable)
	require.False(t, webhook.FailingPoliciesWebhook.Enable)
	require.False(t, webhook.HostStatusWebhook.Enable)
	require.False(t, webhook.VulnerabilitiesWebhook.Enable)
}

func TestGitOpsTeamWebhooks(t *testing.T) {
	teamName := "TestTeamWebhooks"

	ds, _, savedTeams := testing_utils.SetupFullGitOpsPremiumServer(t)

	// Create a new team.
	_, err := ds.NewTeam(context.Background(), &fleet.Team{Name: teamName, Config: fleet.TeamConfig{WebhookSettings: fleet.TeamWebhookSettings{
		FailingPoliciesWebhook: fleet.FailingPoliciesWebhookSettings{Enable: true, DestinationURL: "http://saybye.by"},
		HostStatusWebhook:      &fleet.HostStatusWebhookSettings{Enable: true},
	}}})
	require.NoError(t, err)
	require.NotNil(t, *savedTeams[teamName])

	// Do a GitOps run with no webhook settings.
	t.Setenv("TEST_TEAM_NAME", teamName)
	_, err = runAppNoChecks([]string{"gitops", "-f", "testdata/gitops/team_config_webhook.yml"})
	require.NoError(t, err)

	team, err := ds.TeamByName(context.Background(), teamName)
	require.NoError(t, err)
	require.NotNil(t, team)
	require.NotNil(t, team.Config.WebhookSettings)

	// Check that the team's failing policy webhook settings are disabled and cleared, since the GitOps
	// config doesn't include them.
	require.False(t, team.Config.WebhookSettings.FailingPoliciesWebhook.Enable)
	require.Equal(t, "", team.Config.WebhookSettings.FailingPoliciesWebhook.DestinationURL)
	// Check that the team's host status webhook settings are enabled and set to the new values.
	require.True(t, team.Config.WebhookSettings.HostStatusWebhook.Enable)
	require.Equal(t, "http://coolwebhook.biz", team.Config.WebhookSettings.HostStatusWebhook.DestinationURL)
}

func TestGitOpsGlobalWebhooksAndTicketsEnabled(t *testing.T) {
	ds, appConfig, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

	// Track applied policies and return them with IDs.
	var appliedPolicies []*fleet.Policy
	appliedSpecs := map[string]bool{}
	ds.ApplyPolicySpecsFunc = func(ctx context.Context, authorID uint, specs []*fleet.PolicySpec) error {
		for i, spec := range specs {
			appliedSpecs[spec.Name] = spec.WebhooksAndTicketsEnabled
			appliedPolicies = append(appliedPolicies, &fleet.Policy{
				PolicyData: fleet.PolicyData{
					ID:   uint(i + 1),
					Name: spec.Name,
				},
			})
		}
		return nil
	}
	ds.ListGlobalPoliciesFunc = func(ctx context.Context, opts fleet.ListOptions, platform string) ([]*fleet.Policy, error) {
		return appliedPolicies, nil
	}

	cfgFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = cfgFile.WriteString(fmt.Sprintf(`
controls:
queries:
policies:
  - name: Global Webhook Policy 1
    query: "SELECT 1"
    webhooks_and_tickets_enabled: true
  - name: Global Webhook Policy 2
    query: "SELECT 2"
    webhooks_and_tickets_enabled: true
  - name: Global No Webhook Policy
    query: "SELECT 3"
agent_options:
org_settings:
  server_settings:
    server_url: %s
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: GitOps Test
  secrets:
    - secret: globalSecret
  webhook_settings:
    failing_policies_webhook:
      enable_failing_policies_webhook: true
      destination_url: http://example.com/global-webhook
software:
`, fleetServerURL))
	require.NoError(t, err)

	_, err = runAppNoChecks([]string{"gitops", "-f", cfgFile.Name()})
	require.NoError(t, err)

	require.True(t, (*appConfig).WebhookSettings.FailingPoliciesWebhook.Enable)
	require.Equal(t, "http://example.com/global-webhook", (*appConfig).WebhookSettings.FailingPoliciesWebhook.DestinationURL)

	// Each policy spec carries its automation, and no settings write sets it.
	require.Equal(t, map[string]bool{
		"Global Webhook Policy 1":  true,
		"Global Webhook Policy 2":  true,
		"Global No Webhook Policy": false,
	}, appliedSpecs)
}

func TestGitOpsFleetFailingPoliciesWebhookPolicyIDs(t *testing.T) {
	fleetName := "TestFailingPoliciesPolicyIDs"

	ds, _, savedFleets := testing_utils.SetupFullGitOpsPremiumServer(t)

	// Create a fleet.
	_, err := ds.NewTeam(context.Background(), &fleet.Team{Name: fleetName})
	require.NoError(t, err)
	require.Contains(t, savedFleets, fleetName)

	cfgFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = cfgFile.WriteString(fmt.Sprintf(`
name: %s
settings:
  secrets:
    - secret: "testSecret"
  webhook_settings:
    failing_policies_webhook:
      enable_failing_policies_webhook: true
      destination_url: http://example.com/webhook
      policy_ids:
        - 1
        - 2
software:
queries:
policies:
agent_options:
`, fleetName))
	require.NoError(t, err)

	// policy_ids was removed in Fleet 5, and nothing is applied.
	_, err = runAppNoChecks([]string{"gitops", "-f", cfgFile.Name()})
	require.ErrorContains(t, err, `The "settings.webhook_settings.failing_policies_webhook.policy_ids" key is not available anymore.`)

	savedFleet, err := ds.TeamByName(context.Background(), fleetName)
	require.NoError(t, err)
	require.False(t, savedFleet.Config.WebhookSettings.FailingPoliciesWebhook.Enable)
}

func TestGitOpsFleetWebhooksAndTicketsEnabled(t *testing.T) {
	fleetName := "TestWebhooksAndTicketsEnabled"

	ds, _, savedFleets := testing_utils.SetupFullGitOpsPremiumServer(t)

	// Create a fleet.
	_, err := ds.NewTeam(context.Background(), &fleet.Team{Name: fleetName})
	require.NoError(t, err)
	require.Contains(t, savedFleets, fleetName)

	// Override ApplyPolicySpecs to track applied policies and assign IDs.
	var appliedPolicies []*fleet.Policy
	var appliedSpecs map[string]bool
	ds.ApplyPolicySpecsFunc = func(ctx context.Context, authorID uint, specs []*fleet.PolicySpec) error {
		for i, spec := range specs {
			appliedSpecs[spec.Name] = spec.WebhooksAndTicketsEnabled
			appliedPolicies = append(appliedPolicies, &fleet.Policy{
				PolicyData: fleet.PolicyData{
					ID:   uint(i + 1),
					Name: spec.Name,
				},
			})
		}
		return nil
	}

	// Override ListTeamPolicies to return the applied policies with IDs.
	ds.ListTeamPoliciesFunc = func(
		ctx context.Context, teamID uint, opts fleet.ListOptions, iopts fleet.ListOptions, automationType fleet.PolicyAutomationType, platform string,
	) (fleetPolicies []*fleet.Policy, inheritedPolicies []*fleet.Policy, err error) {
		return appliedPolicies, nil, nil
	}

	t.Run("policy_ids is rejected", func(t *testing.T) {
		appliedPolicies = nil
		appliedSpecs = map[string]bool{}

		cfgFile, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = cfgFile.WriteString(fmt.Sprintf(`
name: %s
settings:
  secrets:
    - secret: "testSecret"
  webhook_settings:
    failing_policies_webhook:
      enable_failing_policies_webhook: true
      destination_url: http://example.com/webhook
      policy_ids:
        - 999
software:
queries:
policies:
  - name: Test Policy
    query: "SELECT 1"
    webhooks_and_tickets_enabled: true
agent_options:
`, fleetName))
		require.NoError(t, err)

		_, err = runAppNoChecks([]string{"gitops", "-f", cfgFile.Name()})
		require.ErrorContains(t, err, `The "settings.webhook_settings.failing_policies_webhook.policy_ids" key is not available anymore.`)
		require.Empty(t, appliedSpecs)
	})

	t.Run("two automations fail before anything is applied", func(t *testing.T) {
		cfgFile, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = cfgFile.WriteString(fmt.Sprintf(`
name: %s
settings:
  secrets:
    - secret: "testSecret"
software:
queries:
policies:
  - name: Two automations
    query: "SELECT 1"
    calendar_events_enabled: true
    webhooks_and_tickets_enabled: true
agent_options:
`, fleetName))
		require.NoError(t, err)

		for _, args := range [][]string{{"gitops", "-f", cfgFile.Name(), "--dry-run"}, {"gitops", "-f", cfgFile.Name()}} {
			appliedSpecs = map[string]bool{}
			_, err = runAppNoChecks(args)
			require.ErrorContains(t, err, fmt.Sprintf(`Couldn't apply policy "Two automations" in %s: a policy can only have one automation, `+
				`but it sets calendar_events_enabled, webhooks_and_tickets_enabled.`, filepath.Base(cfgFile.Name())))
			require.Empty(t, appliedSpecs)
		}
	})

	t.Run("sends webhooks_and_tickets_enabled on each policy", func(t *testing.T) {
		appliedPolicies = nil
		appliedSpecs = map[string]bool{}

		cfgFile, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = cfgFile.WriteString(fmt.Sprintf(`
name: %s
settings:
  secrets:
    - secret: "testSecret"
  webhook_settings:
    failing_policies_webhook:
      destination_url: http://example.com/webhook
software:
queries:
policies:
  - name: Webhook Policy 1
    query: "SELECT 1"
    webhooks_and_tickets_enabled: true
  - name: Webhook Policy 2
    query: "SELECT 2"
    webhooks_and_tickets_enabled: true
  - name: No Webhook Policy
    query: "SELECT 3"
agent_options:
`, fleetName))
		require.NoError(t, err)

		_, err = runAppNoChecks([]string{"gitops", "-f", cfgFile.Name()})
		require.NoError(t, err)

		savedFleet, err := ds.TeamByName(context.Background(), fleetName)
		require.NoError(t, err)
		require.Equal(t, "http://example.com/webhook", savedFleet.Config.WebhookSettings.FailingPoliciesWebhook.DestinationURL)
		require.Equal(t, map[string]bool{"Webhook Policy 1": true, "Webhook Policy 2": true, "No Webhook Policy": false}, appliedSpecs)
	})

	t.Run("does not re-fetch policies when all already exist", func(t *testing.T) {
		// Pre-populate appliedPolicies to simulate policies that already exist.
		appliedPolicies = []*fleet.Policy{
			{PolicyData: fleet.PolicyData{ID: 10, Name: "Existing Policy 1"}},
			{PolicyData: fleet.PolicyData{ID: 20, Name: "Existing Policy 2"}},
		}
		appliedSpecs = map[string]bool{}

		// Track how many times ListTeamPolicies is called.
		listTeamPoliciesCalls := 0
		ds.ListTeamPoliciesFunc = func(
			ctx context.Context, teamID uint, opts fleet.ListOptions, iopts fleet.ListOptions, automationType fleet.PolicyAutomationType, platform string,
		) ([]*fleet.Policy, []*fleet.Policy, error) {
			listTeamPoliciesCalls++
			return appliedPolicies, nil, nil
		}

		cfgFile, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = cfgFile.WriteString(fmt.Sprintf(`
name: %s
settings:
  secrets:
    - secret: "testSecret"
  webhook_settings:
    failing_policies_webhook:
      destination_url: http://example.com/webhook
software:
queries:
policies:
  - name: Existing Policy 1
    query: "SELECT 1"
    webhooks_and_tickets_enabled: true
  - name: Existing Policy 2
    query: "SELECT 2"
    webhooks_and_tickets_enabled: true
agent_options:
`, fleetName))
		require.NoError(t, err)

		_, err = runAppNoChecks([]string{"gitops", "-f", cfgFile.Name()})
		require.NoError(t, err)

		// GetPolicies should only be called once (the initial fetch to diff
		// existing vs. desired policies), not a second time to resolve IDs,
		// since all policies already existed.
		require.Equal(t, 1, listTeamPoliciesCalls)

		require.Equal(t, map[string]bool{"Existing Policy 1": true, "Existing Policy 2": true}, appliedSpecs)
	})
}

func TestGitOpsFeatures(t *testing.T) {
	globalFileBasic := createGlobalFileBasic(t, fleetServerURL, orgName)
	ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

	appConfig := fleet.AppConfig{
		Features: fleet.Features{
			EnableHostUsers:         true,
			EnableSoftwareInventory: true,
			AdditionalQueries:       ptr.RawMessage(json.RawMessage(`{"query_a": "SELECT 1", "query_b": "SELECT 2"}`)),
		},
	}

	globalFileUpdatedFeatures, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFileUpdatedFeatures.WriteString(
		fmt.Sprintf(
			`
controls:
queries:
policies:
agent_options:
org_settings:
  features:
    enable_host_users: false
    enable_software_inventory: false
    additional_queries:
      query_a: "SELECT 1"
  server_settings:
    server_url: %s
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: %s
  secrets:
    - secret: globalSecret
software:
`, fleetServerURL, orgName,
		),
	)
	require.NoError(t, err)

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &appConfig, nil
	}

	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
		appConfig = *config
		return nil
	}

	// Do a GitOps run with updated feature settings.
	_, err = runAppNoChecks([]string{"gitops", "-f", globalFileUpdatedFeatures.Name()})
	require.NoError(t, err)
	require.False(t, appConfig.Features.EnableHostUsers)
	require.False(t, appConfig.Features.EnableSoftwareInventory)

	// Parse the additional queries into a map.
	var additionalQueries map[string]string
	err = json.Unmarshal(*appConfig.Features.AdditionalQueries, &additionalQueries)
	require.NoError(t, err)
	require.Equal(t, 1, len(additionalQueries))
	require.Equal(t, "SELECT 1", additionalQueries["query_a"])

	// Do a GitOps run with no feature settings.
	_, err = runAppNoChecks([]string{"gitops", "-f", globalFileBasic.Name()})
	require.NoError(t, err)

	require.True(t, appConfig.Features.EnableHostUsers)
	require.True(t, appConfig.Features.EnableSoftwareInventory)
	require.Nil(t, appConfig.Features.AdditionalQueries)

	globalFileDetailQueryOverrides, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFileDetailQueryOverrides.WriteString(
		fmt.Sprintf(
			`
controls:
queries:
policies:
agent_options:
org_settings:
  features:
    detail_query_overrides:
      users: null
  server_settings:
    server_url: %s
  org_info:
    contact_url: https://example.com/contact
    org_name: %s
  secrets:
    - secret: globalSecret
software:
`, fleetServerURL, orgName,
		),
	)
	require.NoError(t, err)
	_, err = runAppNoChecks([]string{"gitops", "-f", globalFileDetailQueryOverrides.Name()})
	require.ErrorContains(t, err, `The "org_settings.features.detail_query_overrides" key is not available anymore.`)
}

func TestGitOpsHistoricalData(t *testing.T) {
	ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

	// Start with both sub-keys disabled to verify the GitOps apply flips them.
	appConfig := fleet.AppConfig{
		Features: fleet.Features{
			HistoricalData: fleet.HistoricalDataSettings{
				Uptime:          false,
				Vulnerabilities: false,
			},
		},
	}

	globalFileWithHistoricalData, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFileWithHistoricalData.WriteString(
		fmt.Sprintf(
			`
controls:
queries:
policies:
agent_options:
org_settings:
  features:
    historical_data:
      uptime: true
      vulnerabilities: false
  server_settings:
    server_url: %s
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: %s
  secrets:
    - secret: globalSecret
software:
`, fleetServerURL, orgName,
		),
	)
	require.NoError(t, err)

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &appConfig, nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
		appConfig = *config
		return nil
	}

	// Apply explicit historical_data values via GitOps and verify they're applied.
	_, err = runAppNoChecks([]string{"gitops", "-f", globalFileWithHistoricalData.Name()})
	require.NoError(t, err)
	require.True(t, appConfig.Features.HistoricalData.Uptime)
	require.False(t, appConfig.Features.HistoricalData.Vulnerabilities)

	// Apply a YAML that omits historical_data entirely and verify that values revert
	// to defaults (true).
	globalFileBasic := createGlobalFileBasic(t, fleetServerURL, orgName)
	_, err = runAppNoChecks([]string{"gitops", "-f", globalFileBasic.Name()})
	require.NoError(t, err)
	require.True(t, appConfig.Features.HistoricalData.Uptime,
		"omitted historical_data defaults uptime to true")
	require.True(t, appConfig.Features.HistoricalData.Vulnerabilities,
		"omitted historical_data defaults vulnerabilities to true")

	// Apply a YAML with historical_data.uptime: false but no vulnerabilities
	// key, and verify that uptime is set to false but vulnerabilities remains true.
	globalFileWithUptimeOnly, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = globalFileWithUptimeOnly.WriteString(
		fmt.Sprintf(
			`
controls:
queries:
policies:
agent_options:
org_settings:
  features:
    historical_data:
      uptime: false
  server_settings:
    server_url: %s
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: %s
  secrets:
    - secret: globalSecret
software:
`, fleetServerURL, orgName,
		),
	)
	require.NoError(t, err)
	_, err = runAppNoChecks([]string{"gitops", "-f", globalFileWithUptimeOnly.Name()})
	require.NoError(t, err)
	require.False(t, appConfig.Features.HistoricalData.Uptime,
		"explicit uptime: false is honored")
	require.True(t, appConfig.Features.HistoricalData.Vulnerabilities,
		"omitted vulnerabilities sub-key defaults to true")
}

func TestGitOpsTeamHistoricalDataActivity(t *testing.T) {
	// Test that fleet GitOps properly applies historical_data changes via editTeamFromSpec.
	// This verifies the code path that was fixed to call OnHistoricalDataChanged and
	// emit activities. The activity emission itself is tested in integration tests
	// (see TestModifyTeamHistoricalData in server/service/integration_enterprise_test.go).

	appConfig := &fleet.AppConfig{
		Features: fleet.Features{
			HistoricalData: fleet.HistoricalDataSettings{Uptime: true, Vulnerabilities: true},
		},
	}

	tmpDir := t.TempDir()

	// Create a team YAML with historical_data.uptime flipped to false.
	teamFile, err := os.CreateTemp(tmpDir, "*.yml")
	require.NoError(t, err)
	_, err = teamFile.WriteString(`name: Test Team
settings:
  features:
    historical_data:
      uptime: false
      vulnerabilities: true
`)
	require.NoError(t, err)

	// Use the SetupFullGitOpsPremiumServer which provides comprehensive mocking
	// and will actually call the service methods including editTeamFromSpec.
	ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

	var savedTeam *fleet.Team
	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		if name == "Test Team" && savedTeam != nil {
			return savedTeam, nil
		}
		return nil, &gitopsTestNotFoundError{}
	}

	ds.NewTeamFunc = func(ctx context.Context, team *fleet.Team) (*fleet.Team, error) {
		team.ID = 1
		savedTeam = team
		return team, nil
	}

	ds.SaveTeamFunc = func(ctx context.Context, team *fleet.Team) (*fleet.Team, error) {
		savedTeam = team
		return team, nil
	}

	ds.ListTeamsFunc = func(ctx context.Context, filter fleet.TeamFilter, opt fleet.ListOptions) ([]*fleet.Team, error) {
		if savedTeam != nil {
			return []*fleet.Team{savedTeam}, nil
		}
		return nil, nil
	}

	ds.TeamLiteFunc = func(ctx context.Context, id uint) (*fleet.TeamLite, error) {
		if savedTeam != nil && savedTeam.ID == id {
			return savedTeam.ToTeamLite(), nil
		}
		return nil, &gitopsTestNotFoundError{}
	}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return appConfig, nil
	}

	setupDefaultTeamConfigMocks(ds)

	// Create a global file for the gitops run.
	globalFile := createGlobalFileBasic(t, fleetServerURL, orgName)

	// Apply the GitOps YAMLs. This will call editTeamFromSpec which should now
	// emit activities via OnHistoricalDataChanged.
	_, err = runAppNoChecks([]string{"gitops", "-f", globalFile.Name(), "-f", teamFile.Name()})
	require.NoError(t, err)

	// Verify the team was created/updated with the correct historical_data settings.
	require.NotNil(t, savedTeam, "team should have been created or modified")
	require.False(t, savedTeam.Config.Features.HistoricalData.Uptime,
		"historical_data.uptime should be false from GitOps")
	require.True(t, savedTeam.Config.Features.HistoricalData.Vulnerabilities,
		"historical_data.vulnerabilities should be true from GitOps")
}

func TestGitOpsSSOSettings(t *testing.T) {
	globalFileBasic := createGlobalFileBasic(t, fleetServerURL, orgName)
	ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

	appConfig := fleet.AppConfig{
		SSOSettings: &fleet.SSOSettings{
			SSOProviderSettings: fleet.SSOProviderSettings{
				EntityID:  "some-entity-id",
				IssuerURI: "https://example.com/saml",
				Metadata:  "some-metadata",
				IDPName:   "some-idp-name",
			},
			IDPImageURL:           "https://example.com/logo.png",
			EnableSSO:             true,
			EnableSSOIdPLogin:     true,
			EnableJITProvisioning: true,
			EnableJITRoleSync:     true,
		},
	}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &appConfig, nil
	}

	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
		appConfig = *config
		return nil
	}

	// Do a GitOps run with no sso settings.
	_, err := runAppNoChecks([]string{"gitops", "-f", globalFileBasic.Name()})
	require.NoError(t, err)

	require.Nil(t, appConfig.SSOSettings)
}

func TestGitOpsSSOServerURL(t *testing.T) {
	tmpDir := t.TempDir()
	globalFile, err := os.CreateTemp(tmpDir, "*.yml")
	require.NoError(t, err)
	_, err = globalFile.WriteString(`
controls:
queries:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: ` + fleetServerURL + `
  org_info:
    org_name: ` + orgName + `
  sso_settings:
    entity_id: "test-entity"
    idp_name: "Test IdP"
    metadata: "<xml>test-metadata</xml>"
    enable_sso: true
    sso_server_url: "https://sso.example.com"
  secrets:
    - secret: test-secret
`)
	require.NoError(t, err)
	globalFile.Close()

	ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

	appConfig := fleet.AppConfig{}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &appConfig, nil
	}

	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
		appConfig = *config
		return nil
	}

	// Run GitOps with SSO settings including sso_url
	_, err = runAppNoChecks([]string{"gitops", "-f", globalFile.Name()})
	require.NoError(t, err)

	require.NotNil(t, appConfig.SSOSettings)
	require.Equal(t, "https://sso.example.com", appConfig.SSOSettings.SSOServerURL)
	require.Equal(t, "test-entity", appConfig.SSOSettings.EntityID)
	require.True(t, appConfig.SSOSettings.EnableSSO)
}

func TestGitOpsSMTPSettings(t *testing.T) {
	globalFileBasic := createGlobalFileBasic(t, fleetServerURL, orgName)
	ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

	appConfig := fleet.AppConfig{
		SMTPSettings: &fleet.SMTPSettings{
			SMTPEnabled:              true,
			SMTPConfigured:           true,
			SMTPSenderAddress:        "http://example.com",
			SMTPServer:               "server.example.com",
			SMTPPort:                 587,
			SMTPAuthenticationType:   "smoooth",
			SMTPUserName:             "uzer",
			SMTPPassword:             "pazzword",
			SMTPEnableTLS:            true,
			SMTPAuthenticationMethod: "crunchy",
			SMTPDomain:               "smtp.example.com",
			SMTPVerifySSLCerts:       true,
			SMTPEnableStartTLS:       true,
		},
	}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &appConfig, nil
	}

	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
		appConfig = *config
		return nil
	}

	// A run with no smtp_settings resets them to the defaults.
	_, err := runAppNoChecks([]string{"gitops", "-f", globalFileBasic.Name()})
	require.NoError(t, err)

	require.Equal(t, &fleet.SMTPSettings{
		SMTPPort:                 587,
		SMTPAuthenticationType:   fleet.AuthTypeNameUserNamePassword,
		SMTPAuthenticationMethod: fleet.AuthMethodNamePlain,
		SMTPEnableTLS:            true,
		SMTPVerifySSLCerts:       true,
		SMTPEnableStartTLS:       true,
	}, appConfig.SMTPSettings)
}

func TestGitOpsMDMAuthSettings(t *testing.T) {
	globalFileBasic := createGlobalFileBasic(t, fleetServerURL, orgName)
	ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

	appConfig := fleet.AppConfig{
		MDM: fleet.MDM{
			EndUserAuthentication: fleet.MDMEndUserAuthentication{
				SSOProviderSettings: fleet.SSOProviderSettings{
					EntityID:  "some-entity-id",
					IssuerURI: "https://example.com/saml",
					Metadata:  "some-metadata",
					IDPName:   "some-idp-name",
				},
			},
		},
	}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &appConfig, nil
	}

	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
		appConfig = *config
		return nil
	}

	ds.TeamIDsWithSetupExperienceIdPEnabledFunc = func(ctx context.Context) ([]uint, error) {
		return nil, nil
	}

	// Do a GitOps run with no mdm end user auth settings.
	_, err := runAppNoChecks([]string{"gitops", "-f", globalFileBasic.Name()})
	require.NoError(t, err)

	require.NotNil(t, appConfig.MDM.EndUserAuthentication)
	require.Empty(t, appConfig.MDM.EndUserAuthentication.SSOProviderSettings.EntityID)
	require.Empty(t, appConfig.MDM.EndUserAuthentication.SSOProviderSettings.IssuerURI)
	require.Empty(t, appConfig.MDM.EndUserAuthentication.SSOProviderSettings.Metadata)
	require.Empty(t, appConfig.MDM.EndUserAuthentication.SSOProviderSettings.MetadataURL)
	require.Empty(t, appConfig.MDM.EndUserAuthentication.SSOProviderSettings.IDPName)
}

func TestGitOpsTeamConditionalAccess(t *testing.T) {
	teamName := "TestTeamConditionalAccess"

	ds, _, savedTeams := testing_utils.SetupFullGitOpsPremiumServer(t)

	// Create integration with conditional access enabled.
	_, err := ds.NewTeam(context.Background(), &fleet.Team{Name: teamName, Config: fleet.TeamConfig{
		Integrations: fleet.TeamIntegrations{
			ConditionalAccessEnabled: optjson.SetBool(true),
		},
	}})
	require.NoError(t, err)
	require.NotNil(t, *savedTeams[teamName])

	// Do a GitOps run with conditional access not set.
	t.Setenv("TEST_TEAM_NAME", teamName)
	_, err = runAppNoChecks([]string{"gitops", "-f", "testdata/gitops/team_config_webhook.yml"})
	require.NoError(t, err)

	team, err := ds.TeamByName(context.Background(), teamName)
	require.NoError(t, err)
	require.NotNil(t, team)
	require.True(t, team.Config.Integrations.ConditionalAccessEnabled.Set)
	require.False(t, team.Config.Integrations.ConditionalAccessEnabled.Value)
}

func TestGitOpsNoTeamConditionalAccess(t *testing.T) {
	globalFileBasic := createGlobalFileBasic(t, fleetServerURL, orgName)
	ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

	appConfig := fleet.AppConfig{
		Integrations: fleet.Integrations{
			ConditionalAccessEnabled: optjson.SetBool(true),
		},
	}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &appConfig, nil
	}

	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
		appConfig = *config
		return nil
	}

	// Do a GitOps run with conditional access not set.
	_, err := runAppNoChecks([]string{"gitops", "-f", globalFileBasic.Name()})
	require.NoError(t, err)
	require.True(t, appConfig.Integrations.ConditionalAccessEnabled.Set)
	require.False(t, appConfig.Integrations.ConditionalAccessEnabled.Value)
}

// eulaGitOpsConfig is a global GitOps file whose org_settings.mdm has the given setting. controls is one line under
// controls, or empty.
func eulaGitOpsConfig(controls, mdm string) string {
	return fmt.Sprintf(`
controls:
  %s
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
`, controls, mdm)
}

// writeGitOpsFile writes cfg as a GitOps file in dir, where paths relative to it resolve, and returns its path.
func writeGitOpsFile(t *testing.T, dir, cfg string) string {
	t.Helper()
	path := filepath.Join(dir, "global.yml")
	require.NoError(t, os.WriteFile(path, []byte(cfg), 0o600))
	return path
}

func TestGitOpsEULASetting(t *testing.T) {
	fixturesDir := t.TempDir()

	// Create a temporary PDF file
	pdfContent := []byte("%PDF-1\npdf-test")
	tmpPDF, err := os.CreateTemp(fixturesDir, "*.pdf")
	require.NoError(t, err)
	// Write a minimal valid PDF header so the file is recognized as a PDF.
	_, err = tmpPDF.Write(pdfContent)
	require.NoError(t, err)
	pdfPath, err := filepath.Abs(tmpPDF.Name())
	require.NoError(t, err)

	// Create an invalid temp PDF file
	tmpInvalidPDF, err := os.CreateTemp(fixturesDir, "*.txt")
	require.NoError(t, err)
	_, err = tmpInvalidPDF.Write([]byte("not-a-pdf"))
	require.NoError(t, err)
	invalidPDFPath, err := filepath.Abs(tmpInvalidPDF.Name())
	require.NoError(t, err)

	cases := []struct {
		name             string
		cfg              string
		mockSetup        func(t *testing.T, ds *mock.Store, gitopsDir string)
		dryRunAssertion  func(t *testing.T, ds *mock.Store, out string, err error)
		realRunAssertion func(t *testing.T, ds *mock.Store, out string, err error)
	}{
		{
			name: "valid pdf file (no existing EULA uploaded)",
			cfg:  eulaGitOpsConfig("", fmt.Sprintf(`end_user_license_agreement: "%s"`, pdfPath)),
			mockSetup: func(t *testing.T, ds *mock.Store, dir string) {
				ds.MDMGetEULAMetadataFunc = func(ctx context.Context, platform fleet.MDMEULAPlatform) (*fleet.MDMEULA, error) {
					return nil, &notFoundError{} // No existing EULA
				}
			},
			dryRunAssertion: func(t *testing.T, ds *mock.Store, out string, err error) {
				assert.NoError(t, err)
				assert.Contains(t, out, "[+] would've applied EULA")
				assert.False(t, ds.MDMInsertEULAFuncInvoked)
			},
			realRunAssertion: func(t *testing.T, ds *mock.Store, out string, err error) {
				assert.NoError(t, err)
				assert.Contains(t, out, "[+] applied EULA")
				assert.True(t, ds.MDMInsertEULAFuncInvoked)
			},
		},
		{
			name: "relative path to working dir to pdf file (no existing EULA uploaded)",
			cfg:  eulaGitOpsConfig("", `end_user_license_agreement: "./testdata/gitops/tiny_eula.pdf"`),
			mockSetup: func(t *testing.T, ds *mock.Store, dir string) {
				ds.MDMGetEULAMetadataFunc = func(ctx context.Context, platform fleet.MDMEULAPlatform) (*fleet.MDMEULA, error) {
					return nil, &notFoundError{} // No existing EULA
				}
			},
			dryRunAssertion: func(t *testing.T, ds *mock.Store, out string, err error) {
				assert.Error(t, err)
				assert.ErrorContains(t, err, "error uploading EULA: reading eula file:")
				assert.ErrorContains(t, err, "no such file or directory")
				assert.False(t, ds.MDMInsertEULAFuncInvoked)
			},
			realRunAssertion: func(t *testing.T, ds *mock.Store, out string, err error) {
				assert.Error(t, err)
				assert.ErrorContains(t, err, "error uploading EULA: reading eula file:")
				assert.ErrorContains(t, err, "no such file or directory")
				assert.False(t, ds.MDMInsertEULAFuncInvoked)
			},
		},
		{
			name: "relative path to yaml file to pdf file (no existing EULA uploaded)",
			cfg:  eulaGitOpsConfig("", `end_user_license_agreement: "./lib/eula.pdf"`),
			mockSetup: func(t *testing.T, ds *mock.Store, dir string) {
				err := os.Mkdir(filepath.Join(dir, "lib"), 0o755)
				require.NoError(t, err)
				tmpPDF, err := os.Create(filepath.Join(dir, "lib", "eula.pdf"))
				require.NoError(t, err)
				_, err = tmpPDF.Write(pdfContent)
				require.NoError(t, err)
				err = tmpPDF.Close()
				require.NoError(t, err)

				ds.MDMGetEULAMetadataFunc = func(ctx context.Context, platform fleet.MDMEULAPlatform) (*fleet.MDMEULA, error) {
					return nil, &notFoundError{} // No existing EULA
				}
			},
			dryRunAssertion: func(t *testing.T, ds *mock.Store, out string, err error) {
				assert.NoError(t, err)
				assert.Contains(t, out, "[+] would've applied EULA")
				assert.False(t, ds.MDMInsertEULAFuncInvoked)
			},
			realRunAssertion: func(t *testing.T, ds *mock.Store, out string, err error) {
				assert.NoError(t, err)
				assert.Contains(t, out, "[+] applied EULA")
				assert.True(t, ds.MDMInsertEULAFuncInvoked)
			},
		},
		{
			name: "valid new pdf file (different EULA already uploaded)",
			cfg:  eulaGitOpsConfig("", fmt.Sprintf(`end_user_license_agreement: "%s"`, pdfPath)),
			mockSetup: func(t *testing.T, ds *mock.Store, dir string) {
				ds.MDMGetEULAMetadataFunc = func(ctx context.Context, platform fleet.MDMEULAPlatform) (*fleet.MDMEULA, error) {
					return &fleet.MDMEULA{
						Name:  pdfPath,
						Token: "test-token",
					}, nil
				}
			},
			dryRunAssertion: func(t *testing.T, ds *mock.Store, out string, err error) {
				assert.NoError(t, err)
				assert.Contains(t, out, "[+] would've applied EULA")
				assert.False(t, ds.MDMDeleteEULAFuncInvoked)
				assert.False(t, ds.MDMInsertEULAFuncInvoked)
			},
			realRunAssertion: func(t *testing.T, ds *mock.Store, out string, err error) {
				assert.NoError(t, err)
				assert.Contains(t, out, "[+] applied EULA")
				assert.True(t, ds.MDMDeleteEULAFuncInvoked) // deleted old EULA
				assert.True(t, ds.MDMInsertEULAFuncInvoked) // new EULA was updated
			},
		},
		{
			name: "no EULA specified (no existing EULA uploaded)",
			cfg:  eulaGitOpsConfig("", ""),
			mockSetup: func(t *testing.T, ds *mock.Store, dir string) {
				ds.MDMGetEULAMetadataFunc = func(ctx context.Context, platform fleet.MDMEULAPlatform) (*fleet.MDMEULA, error) {
					return nil, &notFoundError{} // No existing EULA
				}
			},
			dryRunAssertion: func(t *testing.T, ds *mock.Store, out string, err error) {
				assert.NoError(t, err)
				assert.Contains(t, out, "[+] would've applied EULA")
				assert.False(t, ds.MDMDeleteEULAFuncInvoked)
				assert.False(t, ds.MDMInsertEULAFuncInvoked)
			},
			realRunAssertion: func(t *testing.T, ds *mock.Store, out string, err error) {
				assert.NoError(t, err)
				assert.Contains(t, out, "[+] applied EULA")
				assert.False(t, ds.MDMDeleteEULAFuncInvoked) // no EULA to delete
				assert.False(t, ds.MDMInsertEULAFuncInvoked) // no EULA to upload
			},
		},
		{
			name: "deleting existing EULA",
			cfg:  eulaGitOpsConfig("", ""),
			mockSetup: func(t *testing.T, ds *mock.Store, dir string) {
				ds.MDMGetEULAMetadataFunc = func(ctx context.Context, platform fleet.MDMEULAPlatform) (*fleet.MDMEULA, error) {
					return &fleet.MDMEULA{
						Name:  pdfPath,
						Token: "test-token",
					}, nil
				}
			},
			dryRunAssertion: func(t *testing.T, ds *mock.Store, out string, err error) {
				assert.NoError(t, err)
				assert.Contains(t, out, "[+] would've applied EULA")
				assert.False(t, ds.MDMDeleteEULAFuncInvoked)
			},
			realRunAssertion: func(t *testing.T, ds *mock.Store, out string, err error) {
				assert.NoError(t, err)
				assert.Contains(t, out, "[+] applied EULA")
				assert.True(t, ds.MDMDeleteEULAFuncInvoked) // deleted EULA
			},
		},
		{
			name: "not a PDF file",
			cfg:  eulaGitOpsConfig("", fmt.Sprintf(`end_user_license_agreement: "%s"`, invalidPDFPath)),
			mockSetup: func(t *testing.T, ds *mock.Store, dir string) {
				ds.MDMGetEULAMetadataFunc = func(ctx context.Context, platform fleet.MDMEULAPlatform) (*fleet.MDMEULA, error) {
					return nil, &notFoundError{} // No existing EULA
				}
			},
			dryRunAssertion: func(t *testing.T, ds *mock.Store, out string, err error) {
				assert.ErrorContains(t, err, "The file must be a PDF (.pdf).")
			},
			realRunAssertion: func(t *testing.T, ds *mock.Store, out string, err error) {
				assert.ErrorContains(t, err, "The file must be a PDF (.pdf).")
			},
		},
		{
			// The server validates the new file before the old one is deleted, so
			// a rejected file leaves the existing EULA in place.
			name: "not a PDF file replacing an existing EULA keeps it",
			cfg:  eulaGitOpsConfig("", fmt.Sprintf(`end_user_license_agreement: "%s"`, invalidPDFPath)),
			mockSetup: func(t *testing.T, ds *mock.Store, dir string) {
				ds.MDMGetEULAMetadataFunc = func(ctx context.Context, platform fleet.MDMEULAPlatform) (*fleet.MDMEULA, error) {
					return &fleet.MDMEULA{Name: "eula.pdf", Token: "test-token", Sha256: []byte("other")}, nil
				}
			},
			dryRunAssertion: func(t *testing.T, ds *mock.Store, out string, err error) {
				require.ErrorContains(t, err, "The file must be a PDF (.pdf).")
				assert.False(t, ds.MDMDeleteEULAFuncInvoked)
			},
			realRunAssertion: func(t *testing.T, ds *mock.Store, out string, err error) {
				require.ErrorContains(t, err, "The file must be a PDF (.pdf).")
				assert.False(t, ds.MDMDeleteEULAFuncInvoked)
			},
		},
		{
			name: "uploading the same EULA again",
			cfg:  eulaGitOpsConfig("", ""),
			mockSetup: func(t *testing.T, ds *mock.Store, dir string) {
				ds.MDMGetEULAMetadataFunc = func(ctx context.Context, platform fleet.MDMEULAPlatform) (*fleet.MDMEULA, error) {
					hash := sha256.Sum256(pdfContent) // Simulate same EULA
					return &fleet.MDMEULA{
						Name:   pdfPath,
						Token:  "test-token",
						Sha256: hash[:], // Simulate same EULA
					}, nil
				}
			},
			dryRunAssertion: func(t *testing.T, ds *mock.Store, out string, err error) {
				assert.NoError(t, err)
				assert.Contains(t, out, "[+] would've applied EULA")
				assert.False(t, ds.MDMInsertEULAFuncInvoked)
			},
			realRunAssertion: func(t *testing.T, ds *mock.Store, out string, err error) {
				assert.NoError(t, err)
				assert.Contains(t, out, "[+] applied EULA")
				assert.False(t, ds.MDMInsertEULAFuncInvoked) // No new EULA uploaded
			},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

			// these mocks are used for all tests
			ds.MDMInsertEULAFunc = func(ctx context.Context, eula *fleet.MDMEULA) error {
				return nil
			}
			ds.MDMDeleteEULAFunc = func(ctx context.Context, platform fleet.MDMEULAPlatform, token string) error {
				return nil
			}

			cfgPath := writeGitOpsFile(t, fixturesDir, tt.cfg)

			// these mocks are defined in the individual test cases
			tt.mockSetup(t, ds, fixturesDir)

			// Dry run
			out, err := runAppNoChecks([]string{"gitops", "-f", cfgPath, "--dry-run"})
			tt.dryRunAssertion(t, ds, out.String(), err)
			if t.Failed() {
				t.FailNow()
			}

			// Real run
			out, err = runAppNoChecks([]string{"gitops", "-f", cfgPath})
			tt.realRunAssertion(t, ds, out.String(), err)
		})
	}
}

func TestGitOpsWindowsEULASetting(t *testing.T) {
	writeFile := func(t *testing.T, dir, name string, content []byte) string {
		t.Helper()
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, content, 0o600))
		return p
	}

	mdContent := []byte("# Terms\n\nAccept these to continue.\n")
	mdHash := sha256.Sum256(mdContent)

	cases := []struct {
		name            string
		windowsOnServer bool
		windowsInFile   bool
		// mdmSetting is the windows_eula line; "%s" is replaced by the markdown path
		mdmSetting     string
		useNonMarkdown bool
		missingFile    bool
		directory      bool
		content        string
		existing       *fleet.MDMEULA
		wantDryOut     string
		wantRealOut    string
		wantErr        string
		wantInsert     bool
		wantDelete     bool
	}{
		{
			name:            "new file with windows mdm on",
			windowsOnServer: true, windowsInFile: true,
			mdmSetting:  `windows_eula: "%s"`,
			wantDryOut:  "[+] would've applied Windows EULA",
			wantRealOut: "[+] applied Windows EULA",
			wantInsert:  true,
		},
		{
			name:            "relative path",
			windowsOnServer: true, windowsInFile: true,
			mdmSetting:  `windows_eula: "./terms.md"`,
			wantDryOut:  "[+] would've applied Windows EULA",
			wantRealOut: "[+] applied Windows EULA",
			wantInsert:  true,
		},
		{
			name:            "same file already uploaded is a no-op",
			windowsOnServer: true, windowsInFile: true,
			mdmSetting:  `windows_eula: "%s"`,
			existing:    &fleet.MDMEULA{Name: "terms.md", Token: "existing", Sha256: mdHash[:], Platform: fleet.MDMEULAPlatformWindows},
			wantDryOut:  "[+] would've applied Windows EULA",
			wantRealOut: "[+] applied Windows EULA",
		},
		{
			name:            "same content under a new name is replaced",
			windowsOnServer: true, windowsInFile: true,
			mdmSetting:  `windows_eula: "%s"`,
			existing:    &fleet.MDMEULA{Name: "old.md", Token: "existing", Sha256: mdHash[:], Platform: fleet.MDMEULAPlatformWindows},
			wantDryOut:  "[+] would've applied Windows EULA",
			wantRealOut: "[+] applied Windows EULA",
			wantInsert:  true,
			wantDelete:  true,
		},
		{
			name:            "changed content under the same name is replaced",
			windowsOnServer: true, windowsInFile: true,
			mdmSetting:  `windows_eula: "%s"`,
			existing:    &fleet.MDMEULA{Name: "terms.md", Token: "existing", Sha256: []byte("other"), Platform: fleet.MDMEULAPlatformWindows},
			wantDryOut:  "[+] would've applied Windows EULA",
			wantRealOut: "[+] applied Windows EULA",
			wantInsert:  true,
			wantDelete:  true,
		},
		{
			// Read as "no agreement", this would delete the one on the server.
			name:            "a value that isn't a path fails without deleting",
			windowsOnServer: true, windowsInFile: true,
			mdmSetting: `windows_eula: 123`,
			existing:   &fleet.MDMEULA{Name: "terms.md", Token: "existing", Sha256: mdHash[:], Platform: fleet.MDMEULAPlatformWindows},
			wantErr:    "windows_eula: must be the path to a markdown file",
		},
		{
			name:            "absent key deletes the existing agreement",
			windowsOnServer: true, windowsInFile: true,
			existing:    &fleet.MDMEULA{Name: "old.md", Token: "existing", Sha256: []byte("other"), Platform: fleet.MDMEULAPlatformWindows},
			wantDryOut:  "[+] would've applied Windows EULA",
			wantRealOut: "[+] applied Windows EULA",
			wantDelete:  true,
		},
		{
			name:            "not a markdown file fails",
			windowsOnServer: true, windowsInFile: true,
			mdmSetting:     `windows_eula: "%s"`,
			useNonMarkdown: true,
			wantErr:        "must be a markdown (.md) file",
		},
		{
			// The run that turns Windows MDM on applies the agreement after the
			// controls, and a dry run reports it without touching the endpoints.
			name:            "file turns windows mdm on",
			windowsOnServer: false, windowsInFile: true,
			mdmSetting:  `windows_eula: "%s"`,
			wantDryOut:  "[+] would've applied Windows EULA",
			wantRealOut: "[+] applied Windows EULA",
			wantInsert:  true,
		},
		{
			// Checked before anything is applied, so the run can't turn Windows
			// MDM on and then fail on the agreement.
			name:            "missing file fails before applying the config",
			windowsOnServer: false, windowsInFile: true,
			mdmSetting:  `windows_eula: "%s"`,
			missingFile: true,
			wantErr:     "no such file or directory",
		},
		{
			name:            "html that would be dropped fails before applying the config",
			windowsOnServer: false, windowsInFile: true,
			mdmSetting: `windows_eula: "%s"`,
			content:    "# Terms\n\n<div>\nClause 4 applies.\n</div>\n",
			wantErr:    "contains HTML",
		},
		{
			name:            "a directory fails before applying the config",
			windowsOnServer: true, windowsInFile: true,
			mdmSetting: `windows_eula: "%s"`,
			directory:  true,
			wantErr:    "is not a regular file",
		},
		{
			name:            "a blank file fails before applying the config",
			windowsOnServer: true, windowsInFile: true,
			mdmSetting: `windows_eula: "%s"`,
			content:    " \n\t\n",
			wantErr:    "is empty",
		},
		{
			name:            "file over 512 KB fails before applying the config",
			windowsOnServer: false, windowsInFile: true,
			mdmSetting: `windows_eula: "%s"`,
			content:    strings.Repeat("Clause.\n", 70_000),
			wantErr:    "is larger than 512 KB",
		},
		{
			name:            "windows mdm off is reported, not applied",
			windowsOnServer: false, windowsInFile: false,
			mdmSetting:  `windows_eula: "%s"`,
			wantDryOut:  "[!] skipping windows_eula: requires Windows MDM to be turned on",
			wantRealOut: "[!] skipping windows_eula: requires Windows MDM to be turned on",
		},
		{
			name:            "file turns windows mdm off",
			windowsOnServer: true, windowsInFile: false,
			mdmSetting:  `windows_eula: "%s"`,
			wantDryOut:  "[!] skipping windows_eula: requires Windows MDM to be turned on",
			wantRealOut: "[!] skipping windows_eula: requires Windows MDM to be turned on",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			ds, savedAppConfig, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
			(*savedAppConfig).MDM.WindowsEnabledAndConfigured = tt.windowsOnServer

			dir := t.TempDir()
			content := mdContent
			if tt.content != "" {
				content = []byte(tt.content)
			}
			mdPath := writeFile(t, dir, "terms.md", content)
			if tt.useNonMarkdown {
				mdPath = writeFile(t, dir, "terms.txt", mdContent)
			}
			if tt.missingFile {
				mdPath = filepath.Join(dir, "missing.md")
			}
			if tt.directory {
				mdPath = filepath.Join(dir, "folder.md")
				require.NoError(t, os.Mkdir(mdPath, 0o700))
			}
			setting := tt.mdmSetting
			if strings.Contains(setting, "%s") {
				setting = fmt.Sprintf(setting, mdPath)
			}
			cfgPath := writeGitOpsFile(t, dir, eulaGitOpsConfig(fmt.Sprintf("windows_mdm_enabled: %t", tt.windowsInFile), setting))

			// Turning Windows MDM off through the config cleans up profiles, which
			// the shared gitops mocks do not cover.
			ds.CleanupAllHostMDMProfilesForPlatformFunc = func(ctx context.Context, platform string) error { return nil }

			var inserted, deleted []string
			ds.MDMGetEULAMetadataFunc = func(ctx context.Context, platform fleet.MDMEULAPlatform) (*fleet.MDMEULA, error) {
				if platform == fleet.MDMEULAPlatformWindows && tt.existing != nil {
					return tt.existing, nil
				}
				return nil, &notFoundError{}
			}
			ds.MDMInsertEULAFunc = func(ctx context.Context, eula *fleet.MDMEULA) error {
				inserted = append(inserted, string(eula.Platform)+":"+eula.Name)
				return nil
			}
			ds.MDMDeleteEULAFunc = func(ctx context.Context, platform fleet.MDMEULAPlatform, token string) error {
				deleted = append(deleted, string(platform)+":"+token)
				return nil
			}

			// dry run never writes
			out, err := runAppNoChecks([]string{"gitops", "-f", cfgPath, "--dry-run"})
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
			} else {
				require.NoError(t, err, out.String())
				assert.Contains(t, out.String(), tt.wantDryOut)
			}
			assert.Empty(t, inserted, "dry run must not upload")
			assert.Empty(t, deleted, "dry run must not delete")

			out, err = runAppNoChecks([]string{"gitops", "-f", cfgPath})
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.Empty(t, inserted)
				assert.Empty(t, deleted)
				assert.False(t, ds.SaveAppConfigFuncInvoked, "config must not be applied")
				return
			}
			require.NoError(t, err, out.String())
			assert.Contains(t, out.String(), tt.wantRealOut)
			if tt.wantInsert {
				require.Equal(t, []string{string(fleet.MDMEULAPlatformWindows) + ":terms.md"}, inserted)
			} else {
				assert.Empty(t, inserted)
			}
			if tt.wantDelete {
				require.Equal(t, []string{string(fleet.MDMEULAPlatformWindows) + ":existing"}, deleted)
			} else {
				assert.Empty(t, deleted)
			}
		})
	}
}

func TestGitOpsWindowsEULAFreeTierWarns(t *testing.T) {
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:       &fleet.LicenseInfo{Tier: fleet.TierFree},
			KeyValueStore: testing_utils.NewMemKeyValueStore(),
		},
	)
	setupEmptyGitOpsMocks(ds)

	dir := t.TempDir()
	mdPath := filepath.Join(dir, "terms.md")
	require.NoError(t, os.WriteFile(mdPath, []byte("# Terms\n"), 0o600))
	cfgPath := writeGitOpsFile(t, dir, eulaGitOpsConfig("windows_mdm_enabled: false", fmt.Sprintf(`windows_eula: "%s"`, mdPath)))

	out, err := runAppNoChecks([]string{"gitops", "-f", cfgPath})
	require.NoError(t, err, out.String())
	assert.False(t, ds.MDMInsertEULAFuncInvoked)
	assert.Contains(t, out.String(), "[!] skipping windows_eula: requires Fleet Premium")
}

func TestGitOpsWarnsOnDeletedWindowsProfiles(t *testing.T) {
	const (
		fleetName      = "Workstations"
		warningSnippet = "Windows settings from deleted profiles may not be cleanly removed from hosts"
	)
	windowsProfile := func(name string) *fleet.MDMConfigProfilePayload {
		return &fleet.MDMConfigProfilePayload{ProfileUUID: "w" + name, Name: name, Platform: "windows"}
	}

	cases := []struct {
		name    string
		inFleet bool
		// newFleet leaves the fleet uncreated, so the dry run has nothing to look up
		newFleet        bool
		windowsOnServer bool
		windowsInFile   bool
		// keepInFile lists keep.xml under windows_settings
		keepInFile  bool
		current     []*fleet.MDMConfigProfilePayload
		listErr     error
		wantLookup  bool
		wantWarning string
	}{
		{
			name:            "unassigned hosts lose Windows profiles",
			windowsOnServer: true, windowsInFile: true, keepInFile: true,
			current:     []*fleet.MDMConfigProfilePayload{windowsProfile("keep"), windowsProfile("gone"), windowsProfile("also gone")},
			wantLookup:  true,
			wantWarning: `[!] Fleet "Unassigned": some ` + warningSnippet + ". Learn more: " + fleet.WindowsProfileRemovalBehaviorURL,
		},
		{
			name:    "a new fleet has nothing to delete",
			inFleet: true, newFleet: true, windowsOnServer: true, keepInFile: true,
			wantLookup: true,
		},
		{
			name:    "a fleet loses a Windows profile",
			inFleet: true, windowsOnServer: true, keepInFile: true,
			current:     []*fleet.MDMConfigProfilePayload{windowsProfile("keep"), windowsProfile("gone")},
			wantLookup:  true,
			wantWarning: `[!] Fleet "` + fleetName + `": some ` + warningSnippet,
		},
		{
			name:            "every Windows profile is kept",
			windowsOnServer: true, windowsInFile: true, keepInFile: true,
			current:    []*fleet.MDMConfigProfilePayload{windowsProfile("keep")},
			wantLookup: true,
		},
		{
			name:            "only macOS and Android profiles are deleted",
			windowsOnServer: true, windowsInFile: true, keepInFile: true,
			current: []*fleet.MDMConfigProfilePayload{
				windowsProfile("keep"),
				{ProfileUUID: "amac", Name: "mac", Platform: "darwin"},
				{ProfileUUID: "gdroid", Name: "droid", Platform: "android"},
			},
			wantLookup: true,
		},
		{
			// Windows MDM was off, so the deletion sends nothing to hosts.
			name:            "run turns Windows MDM on",
			windowsOnServer: false, windowsInFile: true, keepInFile: true,
			current: []*fleet.MDMConfigProfilePayload{windowsProfile("gone")},
		},
		{
			// Turning Windows MDM off clears the hosts' profiles, so no <Delete> is sent either.
			name:            "run turns Windows MDM off",
			windowsOnServer: true, windowsInFile: false,
			current: []*fleet.MDMConfigProfilePayload{windowsProfile("gone")},
		},
		{
			name:            "failed lookup is reported without failing the run",
			windowsOnServer: true, windowsInFile: true, keepInFile: true,
			listErr:     errors.New("boom"),
			wantLookup:  true,
			wantWarning: "[!] couldn't check for deleted Windows profiles",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			ds, savedAppConfig, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
			(*savedAppConfig).MDM.WindowsEnabledAndConfigured = tt.windowsOnServer
			ds.CleanupAllHostMDMProfilesForPlatformFunc = func(ctx context.Context, platform string) error { return nil }
			// The mock runs on the server's goroutine.
			var (
				mu           sync.Mutex
				listedTeamID *uint
			)
			ds.ListMDMConfigProfilesFunc = func(
				ctx context.Context, teamID *uint, labelFilter fleet.MDMConfigProfileLabelFilter, opt fleet.ListOptions,
			) ([]*fleet.MDMConfigProfilePayload, *fleet.PaginationMetadata, error) {
				mu.Lock()
				listedTeamID = teamID
				mu.Unlock()
				if tt.listErr != nil {
					return nil, nil, tt.listErr
				}
				return tt.current, &fleet.PaginationMetadata{}, nil
			}

			dir := t.TempDir()
			profiles := "[]"
			if tt.keepInFile {
				xml, err := os.ReadFile("testdata/gitops/lib/windows-screenlock.xml")
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(dir, "keep.xml"), xml, 0o600))
				profiles = "\n      - path: ./keep.xml"
			}
			var cfg string
			if tt.inFleet {
				if !tt.newFleet {
					_, err := ds.NewTeam(t.Context(), &fleet.Team{Name: fleetName})
					require.NoError(t, err)
				}
				cfg = fmt.Sprintf(`
name: %s
settings:
  secrets:
    - secret: "fleet-secret"
controls:
  windows_settings:
    configuration_profiles: %s
software:
queries:
policies:
agent_options:
`, fleetName, profiles)
			} else {
				cfg = eulaGitOpsConfig(fmt.Sprintf(`windows_mdm_enabled: %t
  windows_settings:
    configuration_profiles: %s`, tt.windowsInFile, profiles), "")
			}
			cfgPath := writeGitOpsFile(t, dir, cfg)

			for _, dryRun := range []bool{true, false} {
				args := []string{"gitops", "-f", cfgPath}
				if dryRun {
					args = append(args, "--dry-run")
				}
				ds.ListMDMConfigProfilesFuncInvoked = false
				mu.Lock()
				listedTeamID = nil
				mu.Unlock()
				out, err := runAppNoChecks(args)
				require.NoError(t, err, out.String())
				wantLookup := tt.wantLookup && !(dryRun && tt.newFleet)
				assert.Equal(t, wantLookup, ds.ListMDMConfigProfilesFuncInvoked, args)
				if wantLookup {
					mu.Lock()
					gotTeamID := listedTeamID
					mu.Unlock()
					if tt.inFleet {
						team, err := ds.TeamByName(t.Context(), fleetName)
						require.NoError(t, err)
						require.NotNil(t, gotTeamID, args)
						assert.Equal(t, team.ID, *gotTeamID, args)
					} else {
						assert.Nil(t, gotTeamID, args)
					}
				}
				if tt.wantWarning == "" {
					assert.NotContains(t, out.String(), warningSnippet, args)
					assert.NotContains(t, out.String(), "couldn't check for deleted Windows profiles", args)
				} else {
					assert.Equal(t, 1, strings.Count(out.String(), tt.wantWarning), out.String())
				}
			}
		})
	}
}

func TestGitOpsWarnsOnDeletedWindowsProfilesFreeTier(t *testing.T) {
	testCert, testKey, err := apple_mdm.NewSCEPCACertKey()
	require.NoError(t, err)
	fleetCfg := config.TestConfig()
	config.SetTestMDMConfig(t, &fleetCfg, tokenpki.PEMCertificate(testCert.Raw), tokenpki.PEMRSAPrivateKey(testKey), "../../../server/service/testdata")
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:       &fleet.LicenseInfo{Tier: fleet.TierFree},
			FleetConfig:   &fleetCfg,
			KeyValueStore: testing_utils.NewMemKeyValueStore(),
		},
	)
	setupEmptyGitOpsMocks(ds)
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{WindowsEnabledAndConfigured: true}}, nil
	}
	ds.ListMDMConfigProfilesFunc = func(
		ctx context.Context, teamID *uint, labelFilter fleet.MDMConfigProfileLabelFilter, opt fleet.ListOptions,
	) ([]*fleet.MDMConfigProfilePayload, *fleet.PaginationMetadata, error) {
		return []*fleet.MDMConfigProfilePayload{{ProfileUUID: "wgone", Name: "gone", Platform: "windows"}}, &fleet.PaginationMetadata{}, nil
	}

	cfgPath := writeGitOpsFile(t, t.TempDir(), eulaGitOpsConfig(`windows_mdm_enabled: true
  windows_settings:
    configuration_profiles: []`, ""))
	out, err := runAppNoChecks([]string{"gitops", "-f", cfgPath})
	require.NoError(t, err, out.String())
	// Fleet Free has no fleets, so the line doesn't name one.
	assert.Contains(t, out.String(), "[!] Some Windows settings from deleted profiles may not be cleanly removed from hosts. Learn more: "+
		fleet.WindowsProfileRemovalBehaviorURL)
	assert.NotContains(t, out.String(), `Fleet "`)
}

// setupAndroidCertificatesTestMocks sets up common mocks for Android certificate GitOps tests
func setupAndroidCertificatesTestMocks(t *testing.T, ds *mock.Store) []*fleet.CertificateAuthority {
	// Set up certificate authority mocks
	certAuthorities := []*fleet.CertificateAuthority{
		{
			ID:        1,
			Name:      ptr.String("Test CA 1"),
			Type:      string(fleet.CATypeCustomSCEPProxy),
			URL:       ptr.String("https://ca1.example.com"),
			Challenge: ptr.String("challenge1"),
		},
		{
			ID:        2,
			Name:      ptr.String("Test CA 2"),
			Type:      string(fleet.CATypeCustomSCEPProxy),
			URL:       ptr.String("https://ca2.example.com"),
			Challenge: ptr.String("challenge2"),
		},
		{
			ID:                            3,
			Name:                          ptr.String("Test CA 3"),
			Type:                          string(fleet.CATypeDigiCert),
			URL:                           ptr.String("https://ca3.example.com"),
			Challenge:                     ptr.String("challenge3"),
			CertificateCommonName:         ptr.String("foo"),
			CertificateSeatID:             ptr.String("foo"),
			CertificateUserPrincipalNames: &[]string{"foo"},
			APIToken:                      ptr.String("foo"),
			ProfileID:                     ptr.String("foo"),
		},
	}

	ds.GetMDMProfileChecksumsFunc = func(ctx context.Context, teamID uint) (*fleet.MDMProfileChecksums, error) {
		return &fleet.MDMProfileChecksums{}, nil
	}

	ds.BatchSetMDMProfilesFunc = func(
		ctx context.Context, tmID *uint, macProfiles []*fleet.MDMAppleConfigProfile,
		winProfiles []*fleet.MDMWindowsConfigProfile, macDecls []*fleet.MDMAppleDeclaration,
		androidProfiles []*fleet.MDMAndroidConfigProfile, vars []fleet.MDMProfileIdentifierFleetVariables,
	) (updates fleet.MDMProfilesUpdates, err error) {
		return fleet.MDMProfilesUpdates{}, nil
	}

	ds.BulkSetPendingMDMHostProfilesFunc = func(
		ctx context.Context, hostIDs []uint, teamIDs []uint, profileUUIDs []string, hostUUIDs []string,
	) (updates fleet.MDMProfilesUpdates, err error) {
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.SetOrUpdateMDMWindowsConfigProfileFunc = func(ctx context.Context, cp fleet.MDMWindowsConfigProfile) error {
		return nil
	}
	ds.DeleteMDMWindowsConfigProfileByTeamAndNameFunc = func(ctx context.Context, teamID *uint, profileName string) error {
		return nil
	}

	ds.ListCertificateAuthoritiesFunc = func(ctx context.Context) ([]*fleet.CertificateAuthoritySummary, error) {
		summaries := make([]*fleet.CertificateAuthoritySummary, 0, len(certAuthorities))
		for _, ca := range certAuthorities {
			summaries = append(summaries, &fleet.CertificateAuthoritySummary{
				ID:   ca.ID,
				Name: *ca.Name,
				Type: ca.Type,
			})
		}
		return summaries, nil
	}

	ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
		cas := make([]*fleet.CertificateAuthority, len(certAuthorities))
		copy(cas, certAuthorities)
		grouped, err := fleet.GroupCertificateAuthoritiesByType(cas)
		return grouped, err
	}

	// Override LabelIDsByNameFunc to handle empty labels
	ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
		if len(names) == 0 {
			return map[string]uint{}, nil
		}
		return map[string]uint{fleet.BuiltinLabelMacOS14Plus: 1}, nil
	}

	ds.CreatePendingCertificateTemplatesForExistingHostsFunc = func(ctx context.Context, certificateTemplateID uint, teamID uint) (int64, error) {
		return 0, nil
	}
	ds.SetCertificateTemplateVariablesFunc = func(ctx context.Context, certTemplateID uint, fleetVars []fleet.FleetVarName) error {
		return nil
	}

	// Mock for looking up certificate template by team ID and name
	var templateIDCounter uint
	ds.GetCertificateTemplateByTeamIDAndNameFunc = func(ctx context.Context, teamID uint, name string) (*fleet.CertificateTemplateResponse, error) {
		templateIDCounter++
		return &fleet.CertificateTemplateResponse{
			CertificateTemplateResponseSummary: fleet.CertificateTemplateResponseSummary{
				ID:   templateIDCounter,
				Name: name,
			},
			TeamID: teamID,
		}, nil
	}

	ds.GetCertificateTemplatesByIdsAndTeamFunc = func(ctx context.Context, ids []uint, teamID uint) ([]*fleet.CertificateTemplateResponse, error) {
		var results []*fleet.CertificateTemplateResponse
		for _, id := range ids {
			results = append(results, &fleet.CertificateTemplateResponse{
				CertificateTemplateResponseSummary: fleet.CertificateTemplateResponseSummary{
					ID:   id,
					Name: fmt.Sprintf("Certificate %d", id),
				},
				TeamID: teamID,
			})
		}
		return results, nil
	}

	return certAuthorities
}

// TestGitOpsAndroidCertificatesAdd tests adding Android certificates via GitOps
func TestGitOpsAndroidCertificatesAdd(t *testing.T) {
	ds, _, savedTeams := testing_utils.SetupFullGitOpsPremiumServer(t)
	setupAndroidCertificatesTestMocks(t, ds)

	// Track certificate templates that are created
	var createdCertificates []fleet.CertificateTemplate

	ds.BatchUpsertCertificateTemplatesFunc = func(ctx context.Context, certificates []*fleet.CertificateTemplate) ([]uint, error) {
		createdCertificates = nil
		createdMap := make([]uint, 0, len(certificates))
		for _, cert := range certificates {
			createdCertificates = append(createdCertificates, *cert)
			createdMap = append(createdMap, cert.TeamID)
		}
		return createdMap, nil
	}

	// Create team config
	teamConfig := `
name: %s
settings:
  secrets:
    - secret: TestSecret
agent_options:
  config:
    options:
      pack_delimiter: /
  overrides: {}
controls:
  android_settings:
    certificates:
      - name: "Certificate 1"
        certificate_authority_name: "Test CA %d"
        subject_name: "CN=Device Certificate 1"
      - name: "Certificate 2"
        certificate_authority_name: "Test CA %d"
        subject_name: "CN=Device Certificate 2"
policies: []
queries: []
software: null
`

	tmpDir := t.TempDir()
	teamFile, err := os.CreateTemp(tmpDir, "team-*.yml")
	require.NoError(t, err)
	_, err = teamFile.WriteString(fmt.Sprintf(teamConfig, teamName, 1, 2))
	require.NoError(t, err)

	// A dry run checks the certificates of the fleet, which doesn't exist yet, without comparing them with the Unassigned ones.
	ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions,
	) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
		var templates []*fleet.CertificateTemplateResponseSummary
		if teamID == 0 {
			templates = append(templates, &fleet.CertificateTemplateResponseSummary{ID: 1, Name: "Unassigned", CertificateAuthorityId: 1})
		}
		return templates, &fleet.PaginationMetadata{}, nil
	}
	out, err := runAppNoChecks([]string{"gitops", "-f", teamFile.Name(), "--dry-run"})
	require.NoError(t, err)
	require.Contains(t, out.String(), "[+] would've applied 2 Android certificates")
	require.NotContains(t, out.String(), "would've deleted 1 Android certificate")
	require.Empty(t, createdCertificates)

	// Run GitOps
	_, err = runAppNoChecks([]string{"gitops", "-f", teamFile.Name()})
	require.NoError(t, err)

	// Verify certificates were created
	require.Len(t, createdCertificates, 2)
	assert.Equal(t, "Certificate 1", createdCertificates[0].Name)
	assert.Equal(t, uint(1), createdCertificates[0].CertificateAuthorityID)
	assert.Equal(t, "CN=Device Certificate 1", createdCertificates[0].SubjectName)
	assert.Equal(t, "Certificate 2", createdCertificates[1].Name)
	assert.Equal(t, uint(2), createdCertificates[1].CertificateAuthorityID)
	assert.Equal(t, "CN=Device Certificate 2", createdCertificates[1].SubjectName)

	// Verify team was created
	require.Contains(t, savedTeams, teamName)

	// Try the same with a cert that uses a DigiCert CA
	_, err = teamFile.WriteString(fmt.Sprintf(teamConfig, teamName, 2, 3))
	require.NoError(t, err)
	_, err = runAppNoChecks([]string{"gitops", "-f", teamFile.Name()})
	require.Error(t, err)
	require.Contains(t, err.Error(), "Currently, only the custom_scep_proxy certificate authority is supported")

	// Try the same with a non-existent CA
	_, err = teamFile.WriteString(fmt.Sprintf(teamConfig, teamName, 2, 4))
	require.NoError(t, err)
	_, err = runAppNoChecks([]string{"gitops", "-f", teamFile.Name()})
	require.Error(t, err)
	require.Contains(t, err.Error(), "not found")
}

// TestGitOpsAndroidCertificatesChange tests changing existing Android certificates via GitOps
func TestGitOpsAndroidCertificatesChange(t *testing.T) {
	ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
	setupAndroidCertificatesTestMocks(t, ds)

	// Track certificate templates actions
	var updatedCertificates []fleet.CertificateTemplate
	var deletedCertificateIDs []uint

	ds.BatchUpsertCertificateTemplatesFunc = func(ctx context.Context, certificates []*fleet.CertificateTemplate) ([]uint, error) {
		updatedCertificates = nil
		createdMap := make([]uint, 0, len(certificates))
		for _, cert := range certificates {
			updatedCertificates = append(updatedCertificates, *cert)
			createdMap = append(createdMap, cert.TeamID)
		}
		return createdMap, nil
	}

	// Simulate existing certificates
	ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
		existing := []*fleet.CertificateTemplateResponseSummary{
			{
				ID:                     1,
				Name:                   "Certificate 1",
				CertificateAuthorityId: 1,
				SubjectName:            "CN=Original Subject 1",
			},
			{
				ID:                     2,
				Name:                   "Certificate 2",
				CertificateAuthorityId: 2,
				SubjectName:            "CN=Original Subject 2",
			},
		}
		return existing, &fleet.PaginationMetadata{}, nil
	}

	ds.BatchDeleteCertificateTemplatesFunc = func(ctx context.Context, ids []uint) (bool, error) {
		deletedCertificateIDs = append(deletedCertificateIDs, ids...)
		return true, nil
	}

	ds.SetHostCertificateTemplatesToPendingRemoveFunc = func(ctx context.Context, certificateTemplateIDs uint) error {
		return nil
	}

	// Create team config with modified subjectNames
	teamConfig := `
name: %s
settings:
  secrets:
    - secret: TestSecret
  mdm:
    macos_updates:
      minimum_version: null
      deadline: null
    apple_settings:
    setup_experience:
      enable_end_user_authentication: false
    windows_updates:
      deadline_days: null
      grace_period_days: null
    windows_settings:
agent_options:
  config:
    options:
      pack_delimiter: /
  overrides: {}
controls:
  android_settings:
    certificates:
      - name: "Certificate 1"
        certificate_authority_name: "Test CA 1"
        subject_name: "CN=Updated Subject 1"
      - name: "Certificate 2"
        certificate_authority_name: "Test CA 2"
        subject_name: "CN=Updated Subject 2"
policies: []
queries: []
software: null
`

	tmpDir := t.TempDir()
	teamFile, err := os.CreateTemp(tmpDir, "team-*.yml")
	require.NoError(t, err)
	_, err = teamFile.WriteString(fmt.Sprintf(teamConfig, teamName))
	require.NoError(t, err)

	// Run GitOps
	_, err = runAppNoChecks([]string{"gitops", "-f", teamFile.Name()})
	require.NoError(t, err)

	// Verify both certificates were deleted because their SubjectName changed
	require.Len(t, deletedCertificateIDs, 2, "Both certificates should be deleted due to SubjectName changes")
	assert.Contains(t, deletedCertificateIDs, uint(1), "Certificate 1 should be deleted")
	assert.Contains(t, deletedCertificateIDs, uint(2), "Certificate 2 should be deleted")

	// Verify both certificates were recreated with new subject names
	require.Len(t, updatedCertificates, 2, "Both certificates should be recreated")
	assert.Equal(t, "Certificate 1", updatedCertificates[0].Name)
	assert.Equal(t, "CN=Updated Subject 1", updatedCertificates[0].SubjectName)
	assert.Equal(t, "Certificate 2", updatedCertificates[1].Name)
	assert.Equal(t, "CN=Updated Subject 2", updatedCertificates[1].SubjectName)

	// Create team config with modified certificate authorities (swapped CAs)
	updatedCertificates = make([]fleet.CertificateTemplate, 0)
	deletedCertificateIDs = make([]uint, 0)
	teamConfig = `
name: %s
settings:
  secrets:
    - secret: TestSecret
  mdm:
    macos_updates:
      minimum_version: null
      deadline: null
    apple_settings:
    setup_experience:
      enable_end_user_authentication: false
    windows_updates:
      deadline_days: null
      grace_period_days: null
    windows_settings:
agent_options:
  config:
    options:
      pack_delimiter: /
  overrides: {}
controls:
  android_settings:
    certificates:
      - name: "Certificate 1"
        certificate_authority_name: "Test CA 2"
        subject_name: "CN=Original Subject 1"
      - name: "Certificate 2"
        certificate_authority_name: "Test CA 1"
        subject_name: "CN=Original Subject 2"
policies: []
queries: []
software: null
`

	teamFile, err = os.CreateTemp(tmpDir, "team-*.yml")
	require.NoError(t, err)
	_, err = teamFile.WriteString(fmt.Sprintf(teamConfig, teamName))
	require.NoError(t, err)

	// Run GitOps
	_, err = runAppNoChecks([]string{"gitops", "-f", teamFile.Name()})
	require.NoError(t, err)

	// Verify both certificates were deleted because their SubjectName changed
	require.Len(t, deletedCertificateIDs, 2, "Both certificates should be deleted due to SubjectName changes")
	assert.Contains(t, deletedCertificateIDs, uint(1), "Certificate 1 should be deleted")
	assert.Contains(t, deletedCertificateIDs, uint(2), "Certificate 2 should be deleted")

	// Verify both certificates were recreated with new subject names
	require.Len(t, updatedCertificates, 2, "Both certificates should be recreated")
	assert.Equal(t, "Certificate 1", updatedCertificates[0].Name)
	assert.Equal(t, uint(2), updatedCertificates[0].CertificateAuthorityID)
	assert.Equal(t, "Certificate 2", updatedCertificates[1].Name)
	assert.Equal(t, uint(1), updatedCertificates[1].CertificateAuthorityID)

	// Create team config with no changes, make sure we don't delete
	updatedCertificates = make([]fleet.CertificateTemplate, 0)
	deletedCertificateIDs = make([]uint, 0)
	teamConfig = `
name: %s
settings:
  secrets:
    - secret: TestSecret
  mdm:
    macos_updates:
      minimum_version: null
      deadline: null
    apple_settings:
    setup_experience:
      enable_end_user_authentication: false
    windows_updates:
      deadline_days: null
      grace_period_days: null
    windows_settings:
agent_options:
  config:
    options:
      pack_delimiter: /
  overrides: {}
controls:
  android_settings:
    certificates:
      - name: "Certificate 1"
        certificate_authority_name: "Test CA 1"
        subject_name: "CN=Original Subject 1"
      - name: "Certificate 2"
        certificate_authority_name: "Test CA 2"
        subject_name: "CN=Original Subject 2"
policies: []
queries: []
software: null
`

	teamFile, err = os.CreateTemp(tmpDir, "team-*.yml")
	require.NoError(t, err)
	_, err = teamFile.WriteString(fmt.Sprintf(teamConfig, teamName))
	require.NoError(t, err)

	// Run GitOps
	_, err = runAppNoChecks([]string{"gitops", "-f", teamFile.Name()})
	require.NoError(t, err)

	require.Len(t, deletedCertificateIDs, 0, "No certificates should be deleted when there are no changes")
	require.Len(t, updatedCertificates, 2, "Both certificates should be present without changes")
}

// TestGitOpsAndroidCertificatesDeleteOne tests deleting one certificate while leaving others via GitOps
func TestGitOpsAndroidCertificatesDeleteOne(t *testing.T) {
	ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
	setupAndroidCertificatesTestMocks(t, ds)

	// Track what was deleted
	var deletedCertificateIDs []uint
	var remainingCertificates []fleet.CertificateTemplate

	ds.BatchDeleteCertificateTemplatesFunc = func(ctx context.Context, ids []uint) (bool, error) {
		deletedCertificateIDs = ids
		return true, nil
	}

	ds.BatchUpsertCertificateTemplatesFunc = func(ctx context.Context, certificates []*fleet.CertificateTemplate) ([]uint, error) {
		remainingCertificates = nil
		createdMap := make([]uint, 0, len(certificates))
		for _, cert := range certificates {
			remainingCertificates = append(remainingCertificates, *cert)
			createdMap = append(createdMap, cert.TeamID)
		}
		return createdMap, nil
	}

	// Simulate existing certificates
	ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
		existing := []*fleet.CertificateTemplateResponseSummary{
			{
				ID:                     1,
				Name:                   "Certificate 1",
				CertificateAuthorityId: 1,
				SubjectName:            "CN=Device Certificate 1",
			},
			{
				ID:                     2,
				Name:                   "Certificate 2",
				CertificateAuthorityId: 2,
				SubjectName:            "CN=Device Certificate 2",
			},
		}
		return existing, &fleet.PaginationMetadata{}, nil
	}

	ds.GetCertificateTemplatesByIdsAndTeamFunc = func(ctx context.Context, ids []uint, teamID uint) ([]*fleet.CertificateTemplateResponse, error) {
		existing := []*fleet.CertificateTemplateResponse{
			{
				CertificateTemplateResponseSummary: fleet.CertificateTemplateResponseSummary{
					ID:                     1,
					Name:                   "Certificate 1",
					CertificateAuthorityId: 1,
				},
				TeamID: teamID,
			},
		}

		return existing, nil
	}

	ds.SetHostCertificateTemplatesToPendingRemoveFunc = func(ctx context.Context, certificateTemplateIDs uint) error {
		return nil
	}

	// Create team config with only one certificate (Certificate 1 removed)
	teamConfig := `
name: %s
settings:
  secrets:
    - secret: TestSecret
  mdm:
    macos_updates:
      minimum_version: null
      deadline: null
    apple_settings:
    setup_experience:
      enable_end_user_authentication: false
    windows_updates:
      deadline_days: null
      grace_period_days: null
    windows_settings:
agent_options:
  config:
    options:
      pack_delimiter: /
  overrides: {}
controls:
  android_settings:
    certificates:
      - name: "Certificate 2"
        certificate_authority_name: "Test CA 2"
        subject_name: "CN=Device Certificate 2"
policies: []
queries: []
software: null
`

	tmpDir := t.TempDir()
	teamFile, err := os.CreateTemp(tmpDir, "team-*.yml")
	require.NoError(t, err)
	_, err = teamFile.WriteString(fmt.Sprintf(teamConfig, teamName))
	require.NoError(t, err)

	// Run GitOps
	out, err := runAppNoChecks([]string{"gitops", "-f", teamFile.Name()})
	require.NoError(t, err)

	// Verify output mentions deletion
	output := out.String()
	assert.True(t, strings.Contains(output, "deleting") || strings.Contains(output, "deleted"),
		"Expected deletion message in output: %s", output)

	// Verify Certificate 1 was deleted (ID 1)
	require.Len(t, deletedCertificateIDs, 1)
	assert.Contains(t, deletedCertificateIDs, uint(1))

	// Verify Certificate 2 remains
	require.Len(t, remainingCertificates, 1)
	assert.Equal(t, "Certificate 2", remainingCertificates[0].Name)
	assert.Equal(t, "CN=Device Certificate 2", remainingCertificates[0].SubjectName)
}

// TestGitOpsAndroidCertificatesDeleteAll tests deleting all certificates via GitOps
func TestGitOpsAndroidCertificatesDeleteAll(t *testing.T) {
	ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)
	setupAndroidCertificatesTestMocks(t, ds)

	// Track what was deleted
	var deletedCertificateIDs []uint

	ds.BatchDeleteCertificateTemplatesFunc = func(ctx context.Context, ids []uint) (bool, error) {
		deletedCertificateIDs = ids
		return true, nil
	}

	// Simulate existing certificates
	ds.GetCertificateTemplatesByTeamIDFunc = func(ctx context.Context, teamID uint, options fleet.ListOptions) ([]*fleet.CertificateTemplateResponseSummary, *fleet.PaginationMetadata, error) {
		existing := []*fleet.CertificateTemplateResponseSummary{
			{
				ID:                     1,
				Name:                   "Certificate 1",
				CertificateAuthorityId: 1,
			},
			{
				ID:                     2,
				Name:                   "Certificate 2",
				CertificateAuthorityId: 2,
			},
		}
		return existing, &fleet.PaginationMetadata{}, nil
	}

	ds.GetCertificateTemplatesByIdsAndTeamFunc = func(ctx context.Context, ids []uint, teamID uint) ([]*fleet.CertificateTemplateResponse, error) {
		existing := []*fleet.CertificateTemplateResponse{
			{
				CertificateTemplateResponseSummary: fleet.CertificateTemplateResponseSummary{
					ID:                     1,
					Name:                   "Certificate 1",
					CertificateAuthorityId: 1,
				},
				TeamID: teamID,
			},
			{
				CertificateTemplateResponseSummary: fleet.CertificateTemplateResponseSummary{
					ID:                     2,
					Name:                   "Certificate 2",
					CertificateAuthorityId: 2,
				},
				TeamID: teamID,
			},
		}

		return existing, nil
	}

	ds.SetHostCertificateTemplatesToPendingRemoveFunc = func(ctx context.Context, certificateTemplateIDs uint) error {
		return nil
	}

	// Create team config with no certificates
	teamConfig := `
name: %s
settings:
  secrets:
    - secret: TestSecret
  mdm:
    macos_updates:
      minimum_version: null
      deadline: null
    apple_settings:
    setup_experience:
      enable_end_user_authentication: false
    windows_updates:
      deadline_days: null
      grace_period_days: null
    windows_settings:
agent_options:
  config:
    options:
      pack_delimiter: /
  overrides: {}
controls:
  android_settings:
    certificates: []
policies: []
queries: []
software: null
`

	tmpDir := t.TempDir()
	teamFile, err := os.CreateTemp(tmpDir, "team-*.yml")
	require.NoError(t, err)
	_, err = teamFile.WriteString(fmt.Sprintf(teamConfig, teamName))
	require.NoError(t, err)

	// Run GitOps
	out, err := runAppNoChecks([]string{"gitops", "-f", teamFile.Name()})
	require.NoError(t, err)

	// Verify output mentions deletion
	output := out.String()
	assert.True(t, strings.Contains(output, "deleting") || strings.Contains(output, "deleted"),
		"Expected deletion message in output: %s", output)

	// Verify both certificates were deleted
	require.Len(t, deletedCertificateIDs, 2)
	assert.Contains(t, deletedCertificateIDs, uint(1))
	assert.Contains(t, deletedCertificateIDs, uint(2))
}

func TestGitOpsWindowsUpdates(t *testing.T) {
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:       license,
			KeyValueStore: testing_utils.NewMemKeyValueStore(),
		},
	)
	setupEmptyGitOpsMocks(ds)

	const teamName = "Team1"
	var savedTeam *fleet.Team
	team := &fleet.Team{
		ID:        1,
		CreatedAt: time.Now(),
		Name:      teamName,
	}

	// Track calls to Windows updates functions
	var setOrUpdateCalls []fleet.MDMWindowsConfigProfile
	var deleteCalls []struct {
		teamID *uint
		name   string
	}

	ds.SetOrUpdateMDMWindowsConfigProfileFunc = func(ctx context.Context, cp fleet.MDMWindowsConfigProfile) error {
		setOrUpdateCalls = append(setOrUpdateCalls, cp)
		return nil
	}

	ds.DeleteMDMWindowsConfigProfileByTeamAndNameFunc = func(ctx context.Context, teamID *uint, profileName string) error {
		deleteCalls = append(deleteCalls, struct {
			teamID *uint
			name   string
		}{teamID, profileName})
		return nil
	}

	// Common mock setup
	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		if name == teamName && savedTeam != nil {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	ds.SaveTeamFunc = func(ctx context.Context, team *fleet.Team) (*fleet.Team, error) {
		savedTeam = team
		return team, nil
	}
	ds.NewTeamFunc = func(ctx context.Context, newTeam *fleet.Team) (*fleet.Team, error) {
		newTeam.ID = team.ID
		savedTeam = newTeam
		return newTeam, nil
	}
	ds.TeamByFilenameFunc = func(ctx context.Context, filename string) (*fleet.Team, error) {
		if savedTeam != nil && *savedTeam.Filename == filename {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	// Track default team config for team 0
	defaultTeamConfig := &fleet.TeamConfig{}

	ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
		if tid == 0 {
			return &fleet.TeamLite{
				ID:     0,
				Name:   fleet.DisplayNameNoTeam,
				Config: defaultTeamConfig.ToLite(),
			}, nil
		}
		if tid == team.ID {
			return savedTeam.ToTeamLite(), nil
		}
		return nil, nil
	}

	ds.DefaultTeamConfigFunc = func(ctx context.Context) (*fleet.TeamConfig, error) {
		return defaultTeamConfig, nil
	}

	ds.SaveDefaultTeamConfigFunc = func(ctx context.Context, config *fleet.TeamConfig) error {
		defaultTeamConfig = config
		return nil
	}
	ds.HasWindowsUpdateConfigProfileConfiguredFunc = func(ctx context.Context, teamID uint) (bool, error) {
		return false, nil
	}
	// Mock DefaultTeamConfig functions for No Team webhook settings

	t.Run("with values", func(t *testing.T) {
		// Reset call trackers
		setOrUpdateCalls = nil
		deleteCalls = nil
		savedTeam = nil

		teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = teamFile.WriteString(`
controls:
  windows_updates:
    deadline_days: 7
    grace_period_days: 2
queries:
policies:
agent_options:
name: Team1
settings:
  secrets:
    - secret: test
software:
`)
		require.NoError(t, err)

		_ = runAppForTest(t, []string{"gitops", "-f", teamFile.Name()})

		// Verify SetOrUpdateMDMWindowsConfigProfile was called
		require.Len(t, setOrUpdateCalls, 1, "SetOrUpdateMDMWindowsConfigProfile should be called once")
		assert.Equal(t, &team.ID, setOrUpdateCalls[0].TeamID)
		assert.Equal(t, mdm.FleetWindowsOSUpdatesProfileName, setOrUpdateCalls[0].Name)
		assert.NotEmpty(t, setOrUpdateCalls[0].SyncML, "SyncML should contain profile data")

		// Verify DeleteMDMWindowsConfigProfileByTeamAndName was NOT called
		assert.Empty(t, deleteCalls, "DeleteMDMWindowsConfigProfileByTeamAndName should not be called")
	})

	t.Run("with null values", func(t *testing.T) {
		// Reset call trackers
		setOrUpdateCalls = nil
		deleteCalls = nil
		// Keep savedTeam from previous test to simulate updating existing team

		teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = teamFile.WriteString(`
controls:
  windows_updates:
    deadline_days: null
    grace_period_days: null
queries:
policies:
agent_options:
name: Team1
settings:
  secrets:
    - secret: test
software:
`)
		require.NoError(t, err)

		_ = runAppForTest(t, []string{"gitops", "-f", teamFile.Name()})

		// Verify DeleteMDMWindowsConfigProfileByTeamAndName was called
		require.Len(t, deleteCalls, 1, "DeleteMDMWindowsConfigProfileByTeamAndName should be called once")
		assert.Equal(t, &team.ID, deleteCalls[0].teamID)
		assert.Equal(t, mdm.FleetWindowsOSUpdatesProfileName, deleteCalls[0].name)

		// Verify SetOrUpdateMDMWindowsConfigProfile was NOT called
		assert.Empty(t, setOrUpdateCalls, "SetOrUpdateMDMWindowsConfigProfile should not be called")
	})

	t.Run("field omitted", func(t *testing.T) {
		// Reset call trackers
		setOrUpdateCalls = nil
		deleteCalls = nil
		savedTeam = nil

		teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = teamFile.WriteString(`
controls:
queries:
policies:
agent_options:
name: Team1
settings:
  secrets:
    - secret: test
software:
`)
		require.NoError(t, err)

		_ = runAppForTest(t, []string{"gitops", "-f", teamFile.Name()})

		// Verify neither function was called
		assert.Empty(t, setOrUpdateCalls, "SetOrUpdateMDMWindowsConfigProfile should not be called")
		assert.Empty(t, deleteCalls, "DeleteMDMWindowsConfigProfileByTeamAndName should not be called")
	})

	t.Run("os updates with existing OS updates config profile", func(t *testing.T) {
		ds.HasWindowsUpdateConfigProfileConfiguredFunc = func(ctx context.Context, teamID uint) (bool, error) {
			return true, nil
		}
		teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = teamFile.WriteString(`
controls:
  windows_updates:
    deadline_days: 7
    grace_period_days: 2
queries:
policies:
agent_options:
name: Team1
settings:
  secrets:
    - secret: test
software:
`)
		require.NoError(t, err)

		_ = runAppCheckErr(t, []string{"gitops", "-f", teamFile.Name()}, "A custom OS updates profile already exists")
		ds.HasWindowsUpdateConfigProfileConfiguredFunc = func(ctx context.Context, teamID uint) (bool, error) {
			return false, nil
		}
	})
}

func TestComputeLabelChanges(t *testing.T) {
	testCases := []struct {
		name            string
		filename        string
		teamName        string
		existingLabels  []*fleet.LabelSpec
		specifiedLabels []*fleet.LabelSpec
		labelsExcepted  bool
		expected        []spec.LabelChange
	}{
		{
			name:     "labels omitted removes all regular labels when not excepted",
			filename: "config.yml",
			teamName: "team1",
			existingLabels: []*fleet.LabelSpec{
				{Name: "label1", LabelType: fleet.LabelTypeRegular},
				{Name: "built-in", LabelType: fleet.LabelTypeBuiltIn},
			},
			specifiedLabels: nil,
			labelsExcepted:  false,
			expected: []spec.LabelChange{
				{Name: "label1", Op: "-", TeamName: "team1", FileName: "config.yml"},
			},
		},
		{
			name:     "labels empty removes all regular labels when not excepted",
			filename: "config.yml",
			teamName: "team1",
			existingLabels: []*fleet.LabelSpec{
				{Name: "label1", LabelType: fleet.LabelTypeRegular},
				{Name: "built-in", LabelType: fleet.LabelTypeBuiltIn},
			},
			specifiedLabels: []*fleet.LabelSpec{},
			labelsExcepted:  false,
			expected: []spec.LabelChange{
				{Name: "label1", Op: "-", TeamName: "team1", FileName: "config.yml"},
			},
		},
		{
			name:     "labels omitted is a no-op when excepted",
			filename: "config.yml",
			teamName: "team1",
			existingLabels: []*fleet.LabelSpec{
				{Name: "label1", LabelType: fleet.LabelTypeRegular},
			},
			specifiedLabels: nil,
			labelsExcepted:  true,
			expected: []spec.LabelChange{
				{Name: "label1", Op: "~", TeamName: "team1", FileName: "config.yml"},
			},
		},
		{
			name:     "add, remove, and keep labels",
			filename: "config.yml",
			teamName: "team1",
			existingLabels: []*fleet.LabelSpec{
				{Name: "to-remove", LabelType: fleet.LabelTypeRegular},
				{Name: "to-keep", LabelType: fleet.LabelTypeRegular},
			},
			specifiedLabels: []*fleet.LabelSpec{
				{Name: "to-keep"},
				{Name: "to-add"},
			},
			labelsExcepted: false,
			expected: []spec.LabelChange{
				{Name: "to-remove", Op: "-", TeamName: "team1", FileName: "config.yml"},
				{Name: "to-keep", Op: "=", TeamName: "team1", FileName: "config.yml"},
				{Name: "to-add", Op: "+", TeamName: "team1", FileName: "config.yml"},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			changes := computeLabelChanges(tc.filename, tc.teamName, tc.existingLabels, tc.specifiedLabels, tc.labelsExcepted)
			require.ElementsMatch(t, tc.expected, changes)
		})
	}
}

func TestComputeLabelMoves(t *testing.T) {
	t.Run("same name on several fleets is not a move", func(t *testing.T) {
		allChanges := map[string][]spec.LabelChange{
			"team1": {{Name: "shared", Op: "-", TeamName: "team1", FileName: "t1.yml"}},
			"team2": {{Name: "shared", Op: "+", TeamName: "team2", FileName: "t2.yml"}},
			"team3": {{Name: "shared", Op: "+", TeamName: "team3", FileName: "t3.yml"}},
			"team4": {{Name: "shared", Op: "-", TeamName: "team4", FileName: "t4.yml"}},
		}

		moves, err := computeLabelMoves(allChanges)
		require.NoError(t, err)
		require.Empty(t, moves)
	})

	t.Run("global label moved to fleets", func(t *testing.T) {
		allChanges := map[string][]spec.LabelChange{
			spec.LabelAPIGlobalTeamName: {{Name: "move-me", Op: "-", TeamName: spec.LabelAPIGlobalTeamName, FileName: "default.yml"}},
			"team1":                     {{Name: "move-me", Op: "+", TeamName: "team1", FileName: "t1.yml"}},
			"team2":                     {{Name: "move-me", Op: "+", TeamName: "team2", FileName: "t2.yml"}},
		}

		moves, err := computeLabelMoves(allChanges)
		require.NoError(t, err)
		require.Empty(t, moves[spec.LabelAPIGlobalTeamName])
		for _, team := range []string{"team1", "team2"} {
			require.Equal(t, []spec.LabelMovement{{Name: "move-me", FromTeamName: spec.LabelAPIGlobalTeamName, ToTeamName: team}}, moves[team])
		}
	})

	t.Run("fleet labels moved to global", func(t *testing.T) {
		allChanges := map[string][]spec.LabelChange{
			spec.LabelAPIGlobalTeamName: {{Name: "move-me", Op: "+", TeamName: spec.LabelAPIGlobalTeamName, FileName: "default.yml"}},
			"team1":                     {{Name: "move-me", Op: "-", TeamName: "team1", FileName: "t1.yml"}},
			"team2":                     {{Name: "move-me", Op: "-", TeamName: "team2", FileName: "t2.yml"}},
		}

		moves, err := computeLabelMoves(allChanges)
		require.NoError(t, err)
		require.ElementsMatch(t, []spec.LabelMovement{
			{Name: "move-me", FromTeamName: "team1", ToTeamName: spec.LabelAPIGlobalTeamName},
			{Name: "move-me", FromTeamName: "team2", ToTeamName: spec.LabelAPIGlobalTeamName},
		}, moves[spec.LabelAPIGlobalTeamName])
	})

	t.Run("conflict: global label added with a name a fleet uses", func(t *testing.T) {
		for _, fleetOp := range []string{"+", "="} {
			allChanges := map[string][]spec.LabelChange{
				spec.LabelAPIGlobalTeamName: {{Name: "conflict", Op: "+", FileName: "default.yml"}},
				"team1":                     {{Name: "conflict", Op: fleetOp, FileName: "t1.yml"}},
			}
			_, err := computeLabelMoves(allChanges)
			require.ErrorContains(t, err, `can't add label "conflict" to "default.yml"`)
			require.ErrorContains(t, err, fleet.LabelNameInUseByFleetsErrMsg)
		}
	})

	t.Run("conflict: fleet label added with a global label's name", func(t *testing.T) {
		allChanges := map[string][]spec.LabelChange{
			spec.LabelAPIGlobalTeamName: {{Name: "conflict", Op: "=", FileName: "default.yml"}},
			"team1":                     {{Name: "conflict", Op: "+", FileName: "t1.yml"}},
		}
		_, err := computeLabelMoves(allChanges)
		require.ErrorContains(t, err, `can't add label "conflict" to "t1.yml"`)
		require.ErrorContains(t, err, fleet.LabelNameInUseGloballyErrMsg)
	})
}

func TestAppStoreAppAutoUpdateFieldsParsing(t *testing.T) {
	tmpfile, err := os.CreateTemp("", "gitops-appstoreapp-*.yml")
	require.NoError(t, err)
	defer os.Remove(tmpfile.Name())

	yaml := `
name: Test Team
settings: {
  secrets: []
}
agent_options: {}
queries: []
policies: []
software:
  app_store_apps:
    - app_store_id: "1234567890"
      platform: "ios"
      auto_update_enabled: true
      auto_update_window_start: "01:00"
      auto_update_window_end: "05:00"
      self_service: false
      labels_include_any: []
      labels_exclude_any: []
      categories: []
      setup_experience: false
      icon:
        path: ""
      display_name: "Test App"
      configuration:
        path: ""
`
	_, err = tmpfile.WriteString(yaml)
	require.NoError(t, err)
	require.NoError(t, tmpfile.Close())

	appConfig := &fleet.EnrichedAppConfig{}
	appConfig.License = &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	parsed, err := spec.GitOpsFromFile(tmpfile.Name(), "", appConfig, func(string, ...any) {})
	require.NoError(t, err)
	require.NotNil(t, parsed)
	require.NotNil(t, parsed.Software.AppStoreApps)
	require.Len(t, parsed.Software.AppStoreApps, 1)
	app := parsed.Software.AppStoreApps[0]
	require.Equal(t, "1234567890", app.AppStoreID)
	require.Equal(t, "ios", app.Platform)
	require.NotNil(t, app.AutoUpdateEnabled)
	require.True(t, *app.AutoUpdateEnabled)
	require.NotNil(t, app.AutoUpdateStartTime)
	require.Equal(t, "01:00", *app.AutoUpdateStartTime)
	require.NotNil(t, app.AutoUpdateEndTime)
	require.Equal(t, "05:00", *app.AutoUpdateEndTime)
}

func TestGitOpsAppStoreAppAutoUpdate(t *testing.T) {
	// Start mock VPP servers to handle Apple VPP API calls
	testing_utils.StartAndServeVPPServer(t)

	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:       license,
			KeyValueStore: testing_utils.NewMemKeyValueStore(),
		},
	)
	setupEmptyGitOpsMocks(ds)
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{EnabledAndConfigured: true}}, nil
	}

	tokExpire := time.Now().Add(time.Hour)
	token, err := test.CreateVPPTokenEncoded(tokExpire, "fleet", "ca")
	require.NoError(t, err)

	const teamName = "TeamAutoUpdate"
	var savedTeam *fleet.Team
	team := &fleet.Team{
		ID:        1,
		CreatedAt: time.Now(),
		Name:      teamName,
	}

	var setTeamVPPAppsCalls [][]fleet.VPPAppTeam

	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		if name == teamName && savedTeam != nil {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	ds.SaveTeamFunc = func(ctx context.Context, team *fleet.Team) (*fleet.Team, error) {
		savedTeam = team
		return team, nil
	}
	ds.NewTeamFunc = func(ctx context.Context, newTeam *fleet.Team) (*fleet.Team, error) {
		newTeam.ID = team.ID
		savedTeam = newTeam
		return newTeam, nil
	}
	ds.BatchInsertVPPAppsFunc = func(ctx context.Context, apps []*fleet.VPPApp) error {
		for _, app := range apps {
			app.TitleID = 100
		}
		return nil
	}
	ds.TeamByFilenameFunc = func(ctx context.Context, filename string) (*fleet.Team, error) {
		if savedTeam != nil && savedTeam.Filename != nil && *savedTeam.Filename == filename {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	ds.TeamWithExtrasFunc = func(ctx context.Context, tid uint) (*fleet.Team, error) {
		if tid == team.ID && savedTeam != nil {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
		if tid == team.ID && savedTeam != nil {
			return savedTeam.ToTeamLite(), nil
		}
		return nil, nil
	}
	ds.ListTeamsFunc = func(ctx context.Context, filter fleet.TeamFilter, opt fleet.ListOptions) ([]*fleet.Team, error) {
		if savedTeam != nil {
			return []*fleet.Team{savedTeam}, nil
		}
		return nil, nil
	}
	ds.ListSoftwareTitlesFunc = func(ctx context.Context, opt fleet.SoftwareTitleListOptions, tmFilter fleet.TeamFilter) ([]fleet.SoftwareTitleListResult, int, *fleet.PaginationMetadata, error) {
		// Return a software title that matches the app_store_id we're testing (app_store_id "2" is defined in the mock VPP server)
		return []fleet.SoftwareTitleListResult{
			{
				ID:           100,
				AppStoreApps: []fleet.AppStoreAppListItem{{AppStoreID: "2", Platform: fleet.IOSPlatform}},
			},
		}, 1, nil, nil
	}
	ds.GetVPPTokenByTeamIDFunc = func(ctx context.Context, teamID *uint) (*fleet.VPPTokenDB, error) {
		return &fleet.VPPTokenDB{
			ID:          1,
			OrgName:     "fleet",
			Location:    "ca",
			RenewDate:   tokExpire,
			Token:       string(token),
			CountryCode: "us",
		}, nil
	}
	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
		return []*fleet.VPPTokenDB{{
			ID:          1,
			OrgName:     "fleet",
			Location:    "ca",
			RenewDate:   tokExpire,
			Token:       string(token),
			CountryCode: "us",
			Teams:       []fleet.TeamTuple{},
		}}, nil
	}
	ds.GetAssignedVPPAppsFunc = func(ctx context.Context, teamID *uint) (map[fleet.VPPAppID]fleet.VPPAppTeam, error) {
		return map[fleet.VPPAppID]fleet.VPPAppTeam{}, nil
	}
	ds.GetSoftwareCategoryNameToIDMapFunc = func(ctx context.Context, teamID uint, names []string) (map[string]uint, error) {
		return map[string]uint{}, nil
	}
	ds.GetVPPAppMetadataByTeamAndTitleIDFunc = func(ctx context.Context, teamID *uint, titleID uint) (*fleet.VPPAppStoreApp, error) {
		return &fleet.VPPAppStoreApp{
			VPPAppID: fleet.VPPAppID{
				AdamID:   "2",
				Platform: fleet.IOSPlatform,
			},
			VPPAppsTeamsID: team.ID,
		}, nil
	}
	ds.InsertVPPAppWithTeamFunc = func(ctx context.Context, app *fleet.VPPApp, teamID *uint, existingVPPAppTeamID *uint) (*fleet.VPPApp, error) {
		return app, nil
	}
	ds.SetTeamVPPAppsFunc = func(ctx context.Context, teamID *uint, incomingApps []fleet.VPPAppTeam, _ map[string]uint) (bool, error) {
		setTeamVPPAppsCalls = append(setTeamVPPAppsCalls, incomingApps)
		return false, nil
	}
	ds.HardDeleteMDMConfigAssetFunc = func(ctx context.Context, assetName fleet.MDMAssetName) error { return nil }
	ds.InsertOrReplaceMDMConfigAssetFunc = func(ctx context.Context, asset fleet.MDMConfigAsset) error { return nil }
	ds.DeleteMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName) error { return nil }

	// Mock DefaultTeamConfig functions for No Team webhook settings

	t.Run("iOS VPP app with auto update settings sends the settings with its version", func(t *testing.T) {
		setTeamVPPAppsCalls = nil
		savedTeam = nil

		teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = teamFile.WriteString(`
controls:
queries:
policies:
agent_options:
name: TeamAutoUpdate
settings:
  secrets:
    - secret: test
software:
  app_store_apps:
    - app_store_id: "2"
      platform: "ios"
      auto_update_enabled: true
      auto_update_window_start: "01:00"
      auto_update_window_end: "05:00"
      self_service: false
`)
		require.NoError(t, err)

		_ = runAppForTest(t, []string{"gitops", "-f", teamFile.Name()})

		require.Len(t, setTeamVPPAppsCalls, 1, "SetTeamVPPApps should be called once")
		require.Len(t, setTeamVPPAppsCalls[0], 1)
		app := setTeamVPPAppsCalls[0][0]
		assert.Equal(t, "2", app.AdamID)
		require.NotNil(t, app.AutoUpdateEnabled)
		assert.True(t, *app.AutoUpdateEnabled)
		require.NotNil(t, app.AutoUpdateStartTime)
		assert.Equal(t, "01:00", *app.AutoUpdateStartTime)
		require.NotNil(t, app.AutoUpdateEndTime)
		assert.Equal(t, "05:00", *app.AutoUpdateEndTime)
	})

	t.Run("iOS VPP app with two versions sends both versions in list order with their own settings", func(t *testing.T) {
		setTeamVPPAppsCalls = nil
		savedTeam = nil

		teamFileVersions, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = teamFileVersions.WriteString(`
controls:
queries:
policies:
agent_options:
name: TeamAutoUpdate
settings:
  secrets:
    - secret: test
software:
  app_store_apps:
    - app_store_id: "2"
      platform: "ios"
      versions:
        - name: Production
          auto_update_enabled: true
          auto_update_window_start: "01:00"
          auto_update_window_end: "05:00"
        - name: Test
          self_service: true
`)
		require.NoError(t, err)

		_ = runAppForTest(t, []string{"gitops", "-f", teamFileVersions.Name()})

		require.Len(t, setTeamVPPAppsCalls, 1, "SetTeamVPPApps should be called once")
		require.Len(t, setTeamVPPAppsCalls[0], 2)
		production := setTeamVPPAppsCalls[0][0]
		assert.Equal(t, "Production", production.VersionName)
		assert.False(t, production.SelfService)
		require.NotNil(t, production.AutoUpdateEnabled)
		assert.True(t, *production.AutoUpdateEnabled)
		require.NotNil(t, production.AutoUpdateStartTime)
		assert.Equal(t, "01:00", *production.AutoUpdateStartTime)
		testVersion := setTeamVPPAppsCalls[0][1]
		assert.Equal(t, "Test", testVersion.VersionName)
		assert.True(t, testVersion.SelfService)
		require.NotNil(t, testVersion.AutoUpdateEnabled)
		assert.False(t, *testVersion.AutoUpdateEnabled)
	})

	t.Run("no VPP apps sends no app versions", func(t *testing.T) {
		setTeamVPPAppsCalls = nil
		savedTeam = nil

		teamFileNoApps, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = teamFileNoApps.WriteString(`
controls:
queries:
policies:
agent_options:
name: TeamAutoUpdate
settings:
  secrets:
    - secret: test
software:
  app_store_apps: []
`)
		require.NoError(t, err)

		_ = runAppForTest(t, []string{"gitops", "-f", teamFileNoApps.Name()})

		require.Len(t, setTeamVPPAppsCalls, 1, "SetTeamVPPApps should be called once")
		require.Empty(t, setTeamVPPAppsCalls[0], "no app versions should be sent when no VPP apps are provided")
	})

	t.Run("iOS VPP app without auto update settings sends automatic updates turned off", func(t *testing.T) {
		setTeamVPPAppsCalls = nil
		savedTeam = nil

		// Ensure no existing schedules are returned for either source
		teamFileNoSettings, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = teamFileNoSettings.WriteString(`
controls:
queries:
policies:
agent_options:
name: TeamAutoUpdate
settings:
  secrets:
    - secret: test
software:
  app_store_apps:
    - app_store_id: "2"
      platform: "ios"
      self_service: false
`)
		require.NoError(t, err)

		_ = runAppForTest(t, []string{"gitops", "-f", teamFileNoSettings.Name()})

		require.Len(t, setTeamVPPAppsCalls, 1, "SetTeamVPPApps should be called once")
		require.Len(t, setTeamVPPAppsCalls[0], 1)
		app := setTeamVPPAppsCalls[0][0]
		require.NotNil(t, app.AutoUpdateEnabled)
		assert.False(t, *app.AutoUpdateEnabled)
		assert.Nil(t, app.AutoUpdateStartTime)
		assert.Nil(t, app.AutoUpdateEndTime)
	})

	t.Run("invalid auto-update window fails before any app version is sent", func(t *testing.T) {
		setTeamVPPAppsCalls = nil
		savedTeam = nil

		teamFileInvalidWindow, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = teamFileInvalidWindow.WriteString(`
controls:
queries:
policies:
agent_options:
name: TeamAutoUpdate
settings:
  secrets:
    - secret: test
software:
  app_store_apps:
    - app_store_id: "2"
      platform: "ios"
      auto_update_enabled: true
      auto_update_window_start: "25:00"
      auto_update_window_end: "05:00"
      self_service: false
`)
		require.NoError(t, err)

		_, runErr := runAppNoChecks([]string{"gitops", "-f", teamFileInvalidWindow.Name()})
		require.Error(t, runErr, "Expected error for invalid auto-update window")
		require.Empty(t, setTeamVPPAppsCalls, "SetTeamVPPApps should not be called on invalid window")
	})
}

func TestGitOpsAppleOSUpdates(t *testing.T) {
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:       license,
			KeyValueStore: testing_utils.NewMemKeyValueStore(),
		},
	)
	setupEmptyGitOpsMocks(ds)

	// Mock Apple GDMF API (required for validating OS update minimum version settings)
	mdmtest.StartNewAppleGDMFTestServer(t)

	const localTeamName = "Team1"
	var savedTeam *fleet.Team
	baseTeam := &fleet.Team{
		ID:        1,
		CreatedAt: time.Now(),
		Name:      localTeamName,
	}

	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		if name == localTeamName && savedTeam != nil {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	ds.SaveTeamFunc = func(ctx context.Context, t *fleet.Team) (*fleet.Team, error) {
		savedTeam = t
		return t, nil
	}
	ds.NewTeamFunc = func(ctx context.Context, newTeam *fleet.Team) (*fleet.Team, error) {
		newTeam.ID = baseTeam.ID
		savedTeam = newTeam
		return newTeam, nil
	}
	ds.TeamByFilenameFunc = func(ctx context.Context, filename string) (*fleet.Team, error) {
		if savedTeam != nil && savedTeam.Filename != nil && *savedTeam.Filename == filename {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	defaultTeamConfig := &fleet.TeamConfig{}
	ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
		if tid == 0 {
			return &fleet.TeamLite{
				ID:     0,
				Name:   fleet.DisplayNameNoTeam,
				Config: defaultTeamConfig.ToLite(),
			}, nil
		}
		if tid == baseTeam.ID && savedTeam != nil {
			return savedTeam.ToTeamLite(), nil
		}
		return nil, nil
	}
	ds.DefaultTeamConfigFunc = func(ctx context.Context) (*fleet.TeamConfig, error) {
		return defaultTeamConfig, nil
	}
	ds.SaveDefaultTeamConfigFunc = func(ctx context.Context, config *fleet.TeamConfig) error {
		defaultTeamConfig = config
		return nil
	}
	ds.SetOrUpdateMDMAppleDeclarationFunc = func(ctx context.Context, declaration *fleet.MDMAppleDeclaration, usesFleetVars []fleet.FleetVarName, activationAction fleet.MDMAppleActivationAction) (*fleet.MDMAppleDeclaration, error) {
		return &fleet.MDMAppleDeclaration{DeclarationUUID: "test-uuid"}, nil
	}
	ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
		return map[string]uint{
			fleet.BuiltinLabelMacOS14Plus: 1,
			fleet.BuiltinLabelIOS:         2,
			fleet.BuiltinLabelIPadOS:      3,
		}, nil
	}
	ds.HasAppleUpdateConfigProfileConfiguredFunc = func(ctx context.Context, teamID uint) (bool, error) {
		return false, nil
	}

	// teamYAML generates a team YAML with the given controls section.
	teamYAML := func(controlsSection string) string {
		return fmt.Sprintf(`
controls:
%s
queries:
policies:
agent_options:
name: %s
settings:
  secrets:
    - secret: test
software:
`, controlsSection, localTeamName)
	}

	macOSYAML := func(deadline, minimumVersion string) string {
		return teamYAML(fmt.Sprintf("  macos_updates:\n    deadline: %q\n    minimum_version: %q", deadline, minimumVersion))
	}

	iOSYAML := func(deadline, minimumVersion string) string {
		return teamYAML(fmt.Sprintf("  ios_updates:\n    deadline: %q\n    minimum_version: %q", deadline, minimumVersion))
	}

	iPadOSYAML := func(deadline, minimumVersion string) string {
		return teamYAML(fmt.Sprintf("  ipados_updates:\n    deadline: %q\n    minimum_version: %q", deadline, minimumVersion))
	}

	existingTeamWithMacOSUpdates := func(deadline, minimumVersion string) *fleet.Team {
		return &fleet.Team{
			ID:   baseTeam.ID,
			Name: localTeamName,
			Config: fleet.TeamConfig{
				MDM: fleet.TeamMDM{
					MacOSUpdates: fleet.AppleOSUpdateSettings{
						Deadline:       optjson.SetString(deadline),
						MinimumVersion: optjson.SetString(minimumVersion),
					},
				},
			},
		}
	}

	existingTeamWithIOSUpdates := func(deadline, minimumVersion string) *fleet.Team {
		return &fleet.Team{
			ID:   baseTeam.ID,
			Name: localTeamName,
			Config: fleet.TeamConfig{
				MDM: fleet.TeamMDM{
					IOSUpdates: fleet.AppleOSUpdateSettings{
						Deadline:       optjson.SetString(deadline),
						MinimumVersion: optjson.SetString(minimumVersion),
					},
				},
			},
		}
	}

	existingTeamWithIPadOSUpdates := func(deadline, minimumVersion string) *fleet.Team {
		return &fleet.Team{
			ID:   baseTeam.ID,
			Name: localTeamName,
			Config: fleet.TeamConfig{
				MDM: fleet.TeamMDM{
					IPadOSUpdates: fleet.AppleOSUpdateSettings{
						Deadline:       optjson.SetString(deadline),
						MinimumVersion: optjson.SetString(minimumVersion),
					},
				},
			},
		}
	}

	t.Run("macos_updates", func(t *testing.T) {
		t.Run("os updated when existing OS update declaration", func(t *testing.T) {
			ds.HasAppleUpdateConfigProfileConfiguredFunc = func(ctx context.Context, teamID uint) (bool, error) {
				return true, nil
			}
			savedTeam = existingTeamWithMacOSUpdates("2024-03-03", "17.6.1")

			teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
			require.NoError(t, err)
			_, err = teamFile.WriteString(macOSYAML("2024-03-03", "17.6"))
			require.NoError(t, err)

			_ = runAppCheckErr(t, []string{"gitops", "-f", teamFile.Name()}, "A custom OS updates declaration profile already exists")

			ds.HasAppleUpdateConfigProfileConfiguredFunc = func(ctx context.Context, teamID uint) (bool, error) {
				return false, nil
			}
		})

		t.Run("update_new_hosts derives true in latest mode", func(t *testing.T) {
			savedTeam = existingTeamWithMacOSUpdates("", "")

			teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
			require.NoError(t, err)
			// "latest" has no deadline, so deriving from the deadline alone would
			// leave new hosts unenforced.
			_, err = teamFile.WriteString(teamYAML(
				"  macos_updates:\n    minimum_version: \"latest\"\n    deadline_days: 7",
			))
			require.NoError(t, err)

			_ = runAppForTest(t, []string{"gitops", "-f", teamFile.Name()})

			require.Equal(t, optjson.SetBool(true), savedTeam.Config.MDM.MacOSUpdates.UpdateNewHosts)
			require.Equal(t, optjson.SetInt(7), savedTeam.Config.MDM.MacOSUpdates.DeadlineDays)
		})
	})

	t.Run("ios_updates", func(t *testing.T) {
		t.Run("os updated when existing OS update declaration", func(t *testing.T) {
			ds.HasAppleUpdateConfigProfileConfiguredFunc = func(ctx context.Context, teamID uint) (bool, error) {
				return true, nil
			}
			savedTeam = existingTeamWithIOSUpdates("2024-03-03", "17.6.1")

			teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
			require.NoError(t, err)
			_, err = teamFile.WriteString(iOSYAML("2024-03-03", "17.6"))
			require.NoError(t, err)

			_ = runAppCheckErr(t, []string{"gitops", "-f", teamFile.Name()}, "A custom OS updates declaration profile already exists")

			ds.HasAppleUpdateConfigProfileConfiguredFunc = func(ctx context.Context, teamID uint) (bool, error) {
				return false, nil
			}
		})
	})

	t.Run("ipados_updates", func(t *testing.T) {
		t.Run("os updated when existing OS update declaration", func(t *testing.T) {
			ds.HasAppleUpdateConfigProfileConfiguredFunc = func(ctx context.Context, teamID uint) (bool, error) {
				return true, nil
			}
			savedTeam = existingTeamWithIPadOSUpdates("2024-03-03", "17.6.1")

			teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
			require.NoError(t, err)
			_, err = teamFile.WriteString(iPadOSYAML("2024-03-03", "17.6"))
			require.NoError(t, err)

			_ = runAppCheckErr(t, []string{"gitops", "-f", teamFile.Name()}, "A custom OS updates declaration profile already exists")

			ds.HasAppleUpdateConfigProfileConfiguredFunc = func(ctx context.Context, teamID uint) (bool, error) {
				return false, nil
			}
		})
	})
}

func TestGitOpsHostNameTemplate(t *testing.T) {
	// Cannot t.Parallel() — RunServerWithMockedDS sets environment variables.
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	opts := &service.TestServerOpts{
		License:       license,
		KeyValueStore: testing_utils.NewMemKeyValueStore(),
	}
	_, ds := testing_utils.RunServerWithMockedDS(t, opts)
	setupEmptyGitOpsMocks(ds)

	// Mock Apple GDMF API (required for validating OS update minimum version settings)
	mdmtest.StartNewAppleGDMFTestServer(t)

	const (
		localTeamName  = "Team1"
		fleetServerURL = "https://fleet.example.com"
		orgName        = "GitOps Test"
		template       = "iPad $FLEET_VAR_HOST_HARDWARE_SERIAL"
	)

	var savedTeam *fleet.Team
	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		if name == localTeamName && savedTeam != nil {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	ds.SaveTeamFunc = func(ctx context.Context, tm *fleet.Team) (*fleet.Team, error) {
		savedTeam = tm
		return tm, nil
	}
	ds.NewTeamFunc = func(ctx context.Context, newTeam *fleet.Team) (*fleet.Team, error) {
		newTeam.ID = 1
		savedTeam = newTeam
		return newTeam, nil
	}
	ds.TeamByFilenameFunc = func(ctx context.Context, filename string) (*fleet.Team, error) {
		if savedTeam != nil && savedTeam.Filename != nil && *savedTeam.Filename == filename {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	defaultTeamConfig := &fleet.TeamConfig{}
	ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
		if tid == 0 {
			return &fleet.TeamLite{ID: 0, Name: fleet.DisplayNameNoTeam, Config: defaultTeamConfig.ToLite()}, nil
		}
		if tid == 1 && savedTeam != nil {
			return savedTeam.ToTeamLite(), nil
		}
		return nil, nil
	}
	ds.DefaultTeamConfigFunc = func(ctx context.Context) (*fleet.TeamConfig, error) { return defaultTeamConfig, nil }
	ds.SaveDefaultTeamConfigFunc = func(ctx context.Context, config *fleet.TeamConfig) error {
		defaultTeamConfig = config
		return nil
	}
	ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
		return map[string]uint{
			fleet.BuiltinLabelMacOS14Plus: 1,
			fleet.BuiltinLabelIOS:         2,
			fleet.BuiltinLabelIPadOS:      3,
		}, nil
	}
	ds.HasAppleUpdateConfigProfileConfiguredFunc = func(ctx context.Context, teamID uint) (bool, error) { return false, nil }
	ds.BulkUpsertHostDeviceNameEnforcementFunc = func(ctx context.Context, teamID *uint) error { return nil }
	ds.DeleteHostDeviceNameEnforcementForTeamFunc = func(ctx context.Context, teamID *uint) error { return nil }

	// The "No team" / org-level template lives on the global app config, so track
	// it through a mutable stored config for change detection and idempotency.
	storedAppConfig := &fleet.AppConfig{}
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return storedAppConfig.Copy(), nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
		storedAppConfig = config
		return nil
	}

	var emitted []activity_api.ActivityDetails
	var emittedMu sync.Mutex
	opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, a activity_api.ActivityDetails) error {
		emittedMu.Lock()
		defer emittedMu.Unlock()
		emitted = append(emitted, a)
		return nil
	}
	nameTemplateActivities := func() []fleet.ActivityTypeEditedHostNameTemplate {
		emittedMu.Lock()
		defer emittedMu.Unlock()
		var out []fleet.ActivityTypeEditedHostNameTemplate
		for _, a := range emitted {
			if act, ok := a.(fleet.ActivityTypeEditedHostNameTemplate); ok {
				out = append(out, act)
			}
		}
		return out
	}

	writeYAML := func(t *testing.T, body string) string {
		f, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = f.WriteString(body)
		require.NoError(t, err)
		require.NoError(t, f.Close())
		return f.Name()
	}
	teamYAML := func(controlsSection string) string {
		return fmt.Sprintf(`
controls:
%s
queries:
policies:
agent_options:
name: %s
settings:
  secrets:
    - secret: test
software:
`, controlsSection, localTeamName)
	}

	// 0. Dry-run validates but does not persist, and still enforces the
	// fleets-only rule (GitOps CI runs --dry-run on every PR).
	t.Run("dry run does not persist a valid template", func(t *testing.T) {
		ds.BulkUpsertHostDeviceNameEnforcementFuncInvoked = false
		yml := writeYAML(t, teamYAML(fmt.Sprintf("  name_template: %q", template)))
		_ = runAppForTest(t, []string{"gitops", "-f", yml, "--dry-run"})

		require.Nil(t, savedTeam)
		require.False(t, ds.BulkUpsertHostDeviceNameEnforcementFuncInvoked)
		require.Empty(t, nameTemplateActivities())
	})

	t.Run("dry run accepts org-level template but does not persist", func(t *testing.T) {
		ds.BulkUpsertHostDeviceNameEnforcementFuncInvoked = false
		ds.SaveAppConfigFuncInvoked = false
		yml := writeYAML(t, fmt.Sprintf(`
controls:
  name_template: %q
queries:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: %s
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: %s
  secrets:
software:
`, template, fleetServerURL, orgName))
		_ = runAppForTest(t, []string{"gitops", "-f", yml, "--dry-run"})
		require.False(t, ds.SaveAppConfigFuncInvoked)
		require.False(t, ds.BulkUpsertHostDeviceNameEnforcementFuncInvoked)
		require.Empty(t, nameTemplateActivities())
	})

	// 1. Setting the template on a fleet stores it and emits the activity.
	t.Run("set template on fleet", func(t *testing.T) {
		ds.BulkUpsertHostDeviceNameEnforcementFuncInvoked = false
		yml := writeYAML(t, teamYAML(fmt.Sprintf("  name_template: %q", template)))
		_ = runAppForTest(t, []string{"gitops", "-f", yml})

		require.NotNil(t, savedTeam)
		require.Equal(t, template, savedTeam.Config.MDM.HostNameTemplate)
		require.True(t, ds.BulkUpsertHostDeviceNameEnforcementFuncInvoked)

		acts := nameTemplateActivities()
		require.Len(t, acts, 1)
		require.NotNil(t, acts[0].HostNameTemplate)
		require.Equal(t, template, *acts[0].HostNameTemplate)
	})

	// 2. Re-applying the same YAML is a no-op: no re-enqueue, no duplicate activity.
	t.Run("idempotent re-apply", func(t *testing.T) {
		ds.BulkUpsertHostDeviceNameEnforcementFuncInvoked = false
		yml := writeYAML(t, teamYAML(fmt.Sprintf("  name_template: %q", template)))
		_ = runAppForTest(t, []string{"gitops", "-f", yml})

		require.Equal(t, template, savedTeam.Config.MDM.HostNameTemplate)
		require.False(t, ds.BulkUpsertHostDeviceNameEnforcementFuncInvoked)
		require.Len(t, nameTemplateActivities(), 1) // still just the one from step 1
	})

	// 3. Removing the key clears the template (declarative) and emits a null activity.
	t.Run("clear template", func(t *testing.T) {
		ds.DeleteHostDeviceNameEnforcementForTeamFuncInvoked = false
		yml := writeYAML(t, teamYAML(""))
		_ = runAppForTest(t, []string{"gitops", "-f", yml})

		require.Empty(t, savedTeam.Config.MDM.HostNameTemplate)
		require.True(t, ds.DeleteHostDeviceNameEnforcementForTeamFuncInvoked)

		acts := nameTemplateActivities()
		require.Len(t, acts, 2)
		require.Nil(t, acts[1].HostNameTemplate) // cleared → null
	})

	// 4. An invalid variable surfaces the server's 422 validation message through fleetctl.
	t.Run("invalid variable rejected", func(t *testing.T) {
		yml := writeYAML(t, teamYAML(`  name_template: "$FLEET_VAR_NDES_SCEP_CHALLENGE"`))
		_, err := runAppNoChecks([]string{"gitops", "-f", yml})
		require.Error(t, err)
		require.Contains(t, err.Error(), "is not supported in host name templates")
	})

	// 4b. A custom (secret) variable is allowed in name_template: GitOps preserves
	// the placeholder (does not expand it) for the server to validate/expand, and
	// uploads the referenced secret like any other GitOps secret.
	t.Run("secret variable allowed and preserved", func(t *testing.T) {
		t.Setenv("FLEET_SECRET_FOO", "someValue")
		// The base mock provides ValidateEmbeddedSecretsFunc (used by scripts/batch),
		// so leave it alone; only the secret-upload func needs a stub here.
		ds.UpsertSecretVariablesFunc = func(ctx context.Context, secretVariables []fleet.SecretVariable) (created []string, updated []string, err error) {
			return nil, nil, nil
		}
		ds.UpsertSecretVariablesFuncInvoked = false

		yml := writeYAML(t, teamYAML(`  name_template: "iPad $FLEET_SECRET_FOO"`))
		_ = runAppForTest(t, []string{"gitops", "-f", yml})

		// the placeholder is stored on the team (not the expanded value)
		require.Equal(t, "iPad $FLEET_SECRET_FOO", savedTeam.Config.MDM.HostNameTemplate)
		// the referenced secret was collected from the env and uploaded
		require.True(t, ds.UpsertSecretVariablesFuncInvoked)
	})

	// 4c. A secret referenced in name_template that isn't set in the environment
	// fails during GitOps parsing (same as profiles/scripts).
	t.Run("secret variable missing from env is rejected", func(t *testing.T) {
		yml := writeYAML(t, teamYAML(`  name_template: "iPad $FLEET_SECRET_NOT_SET"`))
		_, err := runAppNoChecks([]string{"gitops", "-f", yml})
		require.Error(t, err)
		require.Contains(t, err.Error(), "FLEET_SECRET_NOT_SET")
	})

	// 5. name_template in org-level controls sets the global ("No team") template.
	t.Run("set template at org level", func(t *testing.T) {
		before := len(nameTemplateActivities())
		ds.BulkUpsertHostDeviceNameEnforcementFuncInvoked = false
		storedAppConfig = &fleet.AppConfig{}
		yml := writeYAML(t, fmt.Sprintf(`
controls:
  name_template: %q
queries:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: %s
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: %s
  secrets:
software:
`, template, fleetServerURL, orgName))
		_ = runAppForTest(t, []string{"gitops", "-f", yml})

		require.Equal(t, template, storedAppConfig.MDM.HostNameTemplate.Value)
		require.True(t, ds.BulkUpsertHostDeviceNameEnforcementFuncInvoked)

		acts := nameTemplateActivities()
		require.Len(t, acts, before+1)
		require.Nil(t, acts[len(acts)-1].FleetID, "No team activity carries a nil fleet_id")
		require.NotNil(t, acts[len(acts)-1].HostNameTemplate)
		require.Equal(t, template, *acts[len(acts)-1].HostNameTemplate)
	})

	// 6. name_template in unassigned.yml controls sets the global ("No team") template
	// via the same global-config merge disk encryption uses.
	t.Run("set template for no team", func(t *testing.T) {
		before := len(nameTemplateActivities())
		ds.BulkUpsertHostDeviceNameEnforcementFuncInvoked = false
		storedAppConfig = &fleet.AppConfig{}
		globalFile := createGlobalFileBasic(t, fleetServerURL, orgName)

		// The file must be named exactly "unassigned.yml".
		noTeamPath := filepath.Join(t.TempDir(), "unassigned.yml")
		noTeamFile, err := os.Create(noTeamPath)
		require.NoError(t, err)
		_, err = noTeamFile.WriteString(fmt.Sprintf(`
controls:
  name_template: %q
policies:
name: Unassigned
software:
`, template))
		require.NoError(t, err)
		require.NoError(t, noTeamFile.Close())

		_ = runAppForTest(t, []string{"gitops", "-f", globalFile.Name(), "-f", noTeamPath})

		require.Equal(t, template, storedAppConfig.MDM.HostNameTemplate.Value)
		require.True(t, ds.BulkUpsertHostDeviceNameEnforcementFuncInvoked)

		acts := nameTemplateActivities()
		require.Len(t, acts, before+1)
		require.Nil(t, acts[len(acts)-1].FleetID)
	})

	// 7. An invalid template in unassigned.yml surfaces the server's 422 through fleetctl.
	t.Run("invalid variable rejected for no team", func(t *testing.T) {
		storedAppConfig = &fleet.AppConfig{}
		globalFile := createGlobalFileBasic(t, fleetServerURL, orgName)
		noTeamPath := filepath.Join(t.TempDir(), "unassigned.yml")
		require.NoError(t, os.WriteFile(noTeamPath, []byte(`
controls:
  name_template: "$FLEET_VAR_NDES_SCEP_CHALLENGE"
policies:
name: Unassigned
software:
`), 0o600))

		_, err := runAppNoChecks([]string{"gitops", "-f", globalFile.Name(), "-f", noTeamPath})
		require.Error(t, err)
		require.Contains(t, err.Error(), "is not supported in host name templates")
	})
}

func TestGitOpsWindowsOSUpdates(t *testing.T) {
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:       license,
			KeyValueStore: testing_utils.NewMemKeyValueStore(),
		},
	)
	setupEmptyGitOpsMocks(ds)

	const localTeamName = "Team1"
	var savedTeam *fleet.Team
	baseTeam := &fleet.Team{
		ID:        1,
		CreatedAt: time.Now(),
		Name:      localTeamName,
	}

	// Track calls to SetOrUpdateMDMWindowsConfigProfile, which is invoked by
	// mdmWindowsEnableOSUpdates when windows_updates settings change.
	var setOrUpdateCalls int

	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		if name == localTeamName && savedTeam != nil {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	ds.SaveTeamFunc = func(ctx context.Context, t *fleet.Team) (*fleet.Team, error) {
		savedTeam = t
		return t, nil
	}
	ds.NewTeamFunc = func(ctx context.Context, newTeam *fleet.Team) (*fleet.Team, error) {
		newTeam.ID = baseTeam.ID
		savedTeam = newTeam
		return newTeam, nil
	}
	ds.SetOrUpdateMDMWindowsConfigProfileFunc = func(ctx context.Context, cp fleet.MDMWindowsConfigProfile) error {
		setOrUpdateCalls++
		return nil
	}
	ds.TeamByFilenameFunc = func(ctx context.Context, filename string) (*fleet.Team, error) {
		if savedTeam != nil && savedTeam.Filename != nil && *savedTeam.Filename == filename {
			return savedTeam, nil
		}
		return nil, &notFoundError{}
	}
	defaultTeamConfig := &fleet.TeamConfig{}
	ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
		if tid == 0 {
			return &fleet.TeamLite{
				ID:     0,
				Name:   fleet.DisplayNameNoTeam,
				Config: defaultTeamConfig.ToLite(),
			}, nil
		}
		if tid == baseTeam.ID && savedTeam != nil {
			return savedTeam.ToTeamLite(), nil
		}
		return nil, nil
	}
	ds.DefaultTeamConfigFunc = func(ctx context.Context) (*fleet.TeamConfig, error) {
		return defaultTeamConfig, nil
	}
	ds.SaveDefaultTeamConfigFunc = func(ctx context.Context, config *fleet.TeamConfig) error {
		defaultTeamConfig = config
		return nil
	}
	ds.SetOrUpdateMDMAppleDeclarationFunc = func(ctx context.Context, declaration *fleet.MDMAppleDeclaration, usesFleetVars []fleet.FleetVarName, activationAction fleet.MDMAppleActivationAction) (*fleet.MDMAppleDeclaration, error) {
		return &fleet.MDMAppleDeclaration{DeclarationUUID: "test-uuid"}, nil
	}
	ds.HasWindowsUpdateConfigProfileConfiguredFunc = func(ctx context.Context, teamID uint) (bool, error) {
		return false, nil
	}

	teamYAML := func(deadlineDays, gracePeriodDays int) string {
		return fmt.Sprintf(`
controls:
  windows_updates:
    deadline_days: %d
    grace_period_days: %d
queries:
policies:
agent_options:
name: %s
settings:
  secrets:
    - secret: test
software:
`, deadlineDays, gracePeriodDays, localTeamName)
	}

	existingTeamWithWindowsUpdates := func(deadlineDays, gracePeriodDays int) *fleet.Team {
		return &fleet.Team{
			ID:   baseTeam.ID,
			Name: localTeamName,
			Config: fleet.TeamConfig{
				MDM: fleet.TeamMDM{
					WindowsUpdates: fleet.WindowsUpdates{
						DeadlineDays:    optjson.SetInt(deadlineDays),
						GracePeriodDays: optjson.SetInt(gracePeriodDays),
					},
				},
			},
		}
	}

	t.Run("same values do not trigger SetOrUpdateMDMWindowsConfigProfile", func(t *testing.T) {
		setOrUpdateCalls = 0
		savedTeam = existingTeamWithWindowsUpdates(7, 2)

		teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = teamFile.WriteString(teamYAML(7, 2))
		require.NoError(t, err)

		_ = runAppForTest(t, []string{"gitops", "-f", teamFile.Name()})

		assert.Equal(t, 0, setOrUpdateCalls, "SetOrUpdateMDMWindowsConfigProfile should not be called when values are unchanged")
	})

	t.Run("changed deadline_days triggers SetOrUpdateMDMWindowsConfigProfile", func(t *testing.T) {
		setOrUpdateCalls = 0
		savedTeam = existingTeamWithWindowsUpdates(7, 2)

		teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = teamFile.WriteString(teamYAML(14, 2))
		require.NoError(t, err)

		_ = runAppForTest(t, []string{"gitops", "-f", teamFile.Name()})

		assert.Equal(t, 1, setOrUpdateCalls, "SetOrUpdateMDMWindowsConfigProfile should be called when deadline_days changes")
	})

	t.Run("changed grace_period_days triggers SetOrUpdateMDMWindowsConfigProfile", func(t *testing.T) {
		setOrUpdateCalls = 0
		savedTeam = existingTeamWithWindowsUpdates(7, 2)

		teamFile, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = teamFile.WriteString(teamYAML(7, 4))
		require.NoError(t, err)

		_ = runAppForTest(t, []string{"gitops", "-f", teamFile.Name()})

		assert.Equal(t, 1, setOrUpdateCalls, "SetOrUpdateMDMWindowsConfigProfile should be called when grace_period_days changes")
	})
}

func TestGitOpsFleetNameRules(t *testing.T) {
	// Cannot t.Parallel() — RunServerWithMockedDS sets environment variables.
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(t, &service.TestServerOpts{
		License:       license,
		KeyValueStore: testing_utils.NewMemKeyValueStore(),
	})
	setupEmptyGitOpsMocks(ds)
	setupDefaultTeamConfigMocks(ds)
	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		return nil, &notFoundError{}
	}
	ds.TeamByFilenameFunc = func(ctx context.Context, filename string) (*fleet.Team, error) {
		return nil, &notFoundError{}
	}
	ds.NewTeamFunc = func(ctx context.Context, newTeam *fleet.Team) (*fleet.Team, error) {
		return nil, errors.New("no fleet may be created")
	}

	writeFleet := func(t *testing.T, dir, filename, name string) string {
		path := filepath.Join(dir, filename)
		require.NoError(t, os.WriteFile(path, fmt.Appendf(nil, `
controls:
reports:
policies:
agent_options:
name: %q
settings:
  secrets:
    - secret: %q
software:
`, name, filename), 0o600))
		return path
	}
	requireNothingApplied := func(t *testing.T) {
		require.False(t, ds.NewTeamFuncInvoked)
		require.False(t, ds.SaveTeamFuncInvoked)
		require.False(t, ds.ApplyEnrollSecretsFuncInvoked)
	}

	for _, dryRun := range []bool{true, false} {
		args := func(files ...string) []string {
			a := []string{"gitops"}
			for _, f := range files {
				a = append(a, "-f", f)
			}
			if dryRun {
				a = append(a, "--dry-run")
			}
			return a
		}

		t.Run(fmt.Sprintf("names that only differ by ignored characters, dry run %t", dryRun), func(t *testing.T) {
			for _, names := range [][2]string{
				{"Work Stations", "work-stations"},
				{"Workstations", "Workstations 💻"},
				{"Workstations!", "WORK_STATIONS"},
				{"開発チーム", "開発・チーム"},
				{"straße", "Strasse"},
			} {
				dir := t.TempDir()
				first := writeFleet(t, dir, "first.yml", names[0])
				second := writeFleet(t, dir, "second.yml", names[1])
				// A valid fleet listed first must not be applied before the check runs.
				valid := writeFleet(t, dir, "valid.yml", "Servers")

				_, err := runAppNoChecks(args(valid, first, second))
				require.ErrorContains(t, err, fmt.Sprintf(
					"duplicate fleet names in GitOps files: %q and %q both resolve to the same fleet name. Please try another name.",
					first, second), names)
				requireNothingApplied(t)
			}
		})

		t.Run(fmt.Sprintf("name with no letter or number, dry run %t", dryRun), func(t *testing.T) {
			for _, name := range []string{"🚀", "🚀🚀🚀", "!!!", "---", "「」", "・・・"} {
				dir := t.TempDir()
				valid := writeFleet(t, dir, "valid.yml", "Servers")
				invalid := writeFleet(t, dir, "invalid.yml", name)

				_, err := runAppNoChecks(args(valid, invalid))
				require.ErrorContains(t, err, "fleet 'name' must include at least one letter or number", name)
				requireNothingApplied(t)
			}
		})

	}

	t.Run("distinct names pass the dry run", func(t *testing.T) {
		dir := t.TempDir()
		_, err := runAppNoChecks([]string{
			"gitops", "--dry-run",
			"-f", writeFleet(t, dir, "workstations.yml", "Workstations"),
			"-f", writeFleet(t, dir, "workstations2.yml", "Workstations 2"),
			"-f", writeFleet(t, dir, "dev.yml", "開発"),
			"-f", writeFleet(t, dir, "rocket.yml", "Fleet 🚀"),
			"-f", writeFleet(t, dir, "ram.yml", "राम"),
			"-f", writeFleet(t, dir, "ram2.yml", "रम"),
		})
		require.NoError(t, err)

		// Unassigned is fleet 0, so a fleet whose name only differs from it by ignored characters is not a duplicate of
		// another file. The server rejects it as too similar to a reserved name.
		globalFile := filepath.Join(dir, "default.yml")
		require.NoError(t, os.WriteFile(globalFile, []byte(`
controls:
reports:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: https://example.com
  org_info:
    org_name: Fleet
  secrets:
labels:
`), 0o600))
		unassignedFile := filepath.Join(dir, "unassigned.yml")
		require.NoError(t, os.WriteFile(unassignedFile, []byte("name: Unassigned\npolicies:\ncontrols:\nsoftware:\n"), 0o600))
		_, err = runAppNoChecks([]string{"gitops", "--dry-run", "-f", globalFile, "-f", unassignedFile,
			"-f", writeFleet(t, dir, "un-assigned.yml", "Un-assigned")})
		require.ErrorContains(t, err, `"Un-assigned" is too similar to the reserved name "Unassigned"`)
	})
}

// TestGitOpsMacOSSetupScriptWithManualAgentInstallConflict verifies that both
// dry-run and real gitops runs fail when macos_manual_agent_install is true and
// macos_script is set. Regression test for
// https://github.com/fleetdm/fleet/issues/34464
func TestGitOpsMacOSSetupScriptWithManualAgentInstallConflict(t *testing.T) {
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:       license,
			KeyValueStore: testing_utils.NewMemKeyValueStore(),
		},
	)
	setupEmptyGitOpsMocks(ds)
	setupDefaultTeamConfigMocks(ds)

	// Create a setup experience script file on disk
	dir := t.TempDir()
	scriptFile, err := os.CreateTemp(dir, "*.sh")
	require.NoError(t, err)
	_, err = scriptFile.WriteString(`echo "setup script"`)
	require.NoError(t, err)
	err = scriptFile.Close()
	require.NoError(t, err)

	t.Run("team", func(t *testing.T) {
		ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
			return nil, &notFoundError{}
		}
		ds.TeamByFilenameFunc = func(ctx context.Context, filename string) (*fleet.Team, error) {
			return nil, &notFoundError{}
		}
		ds.TeamConflictsWithNameFunc = func(ctx context.Context, name string, excludeID uint) (*fleet.Team, error) {
			return nil, nil
		}

		teamFile, err := os.CreateTemp(dir, "*.yml")
		require.NoError(t, err)
		_, err = teamFile.WriteString(fmt.Sprintf(`
controls:
  setup_experience:
    macos_manual_agent_install: true
    macos_script: %s
queries:
policies:
agent_options:
name: %s
settings:
  secrets: [{"secret":"enroll_secret"}]
software:
`, scriptFile.Name(), t.Name()))
		require.NoError(t, err)

		// Dry run should fail
		_, err = runAppNoChecks([]string{"gitops", "-f", teamFile.Name(), "--dry-run"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "macos_manual_agent_install")

		// Real run should fail
		_, err = runAppNoChecks([]string{"gitops", "-f", teamFile.Name()})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "macos_manual_agent_install")
	})

	t.Run("no team", func(t *testing.T) {
		globalFile, err := os.CreateTemp(dir, "*.yml")
		require.NoError(t, err)
		_, err = globalFile.WriteString(fmt.Sprintf(`
agent_options:
org_settings:
  server_settings:
    server_url: %s
  org_info:
    org_name: %s
  secrets:
policies:
reports:
`, fleetServerURL, orgName))
		require.NoError(t, err)

		noTeamFilePath := filepath.Join(dir, "unassigned.yml")
		noTeamFile, err := os.Create(noTeamFilePath)
		require.NoError(t, err)
		_, err = noTeamFile.WriteString(fmt.Sprintf(`name: Unassigned
policies:
controls:
  setup_experience:
    macos_manual_agent_install: true
    macos_script: %s
software:
`, scriptFile.Name()))
		require.NoError(t, err)

		// Dry run should fail
		_, err = runAppNoChecks([]string{"gitops", "-f", globalFile.Name(), "-f", noTeamFilePath, "--dry-run"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "macos_manual_agent_install")

		// Real run should fail
		_, err = runAppNoChecks([]string{"gitops", "-f", globalFile.Name(), "-f", noTeamFilePath})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "macos_manual_agent_install")
	})
}

func TestGitOpsQueryLabelsMutexRejection(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables

	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(t, &service.TestServerOpts{License: license})
	setupEmptyGitOpsMocks(ds)

	tmpFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = tmpFile.WriteString(`
controls:
policies:
agent_options:
labels:
  - name: lbl-a
    description: A
    label_membership_type: dynamic
    query: SELECT 1
  - name: lbl-b
    description: B
    label_membership_type: dynamic
    query: SELECT 2
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: GitOps Test
  secrets:
queries:
  - name: bad-query
    description: invalid mutex
    query: SELECT 1
    labels_include_any:
      - lbl-a
    labels_include_all:
      - lbl-b
`)
	require.NoError(t, err)

	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name()})
	require.Error(t, err)
	require.ErrorContains(t, err, "bad-query")
	require.ErrorContains(t, err, "labels_include_any")
	require.ErrorContains(t, err, "labels_include_all")
}

func TestGitOpsQueryLabelsIncludeAllUnknownLabel(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables

	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(t, &service.TestServerOpts{License: license})
	setupEmptyGitOpsMocks(ds)

	tmpFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = tmpFile.WriteString(`
controls:
policies:
agent_options:
labels:
  - name: known-label
    description: known
    label_membership_type: dynamic
    query: SELECT 1
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: GitOps Test
  secrets:
queries:
  - name: refs-missing
    description: references undefined label
    query: SELECT 1
    labels_include_all:
      - does-not-exist
`)
	require.NoError(t, err)

	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name()})
	require.Error(t, err)
	require.ErrorContains(t, err, "missing labels")
}

func TestGitOpsPolicyLabelsIncludeAllMutexRejection(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables

	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(t, &service.TestServerOpts{License: license})
	setupEmptyGitOpsMocks(ds)

	tmpFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = tmpFile.WriteString(`
controls:
queries:
agent_options:
labels:
  - name: lbl-a
    description: A
    label_membership_type: dynamic
    query: SELECT 1
  - name: lbl-b
    description: B
    label_membership_type: dynamic
    query: SELECT 2
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: GitOps Test
  secrets:
policies:
  - name: bad-policy
    description: invalid mutex
    query: SELECT 1
    resolution: ""
    platform: linux
    labels_include_any:
      - lbl-a
    labels_include_all:
      - lbl-b
`)
	require.NoError(t, err)

	// A policy may combine one include scope with one exclude scope, but not two
	// include scopes; this should be rejected before any API call is made.
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name()})
	require.Error(t, err)
	require.ErrorContains(t, err, "bad-policy")
	require.ErrorContains(t, err, "at most one of labels_include_any or labels_include_all")
}

func TestGitOpsPolicyLabelsExcludeAllRequiresPremium(t *testing.T) {
	license := &fleet.LicenseInfo{Tier: fleet.TierFree}
	_, ds := testing_utils.RunServerWithMockedDS(t, &service.TestServerOpts{License: license})
	setupEmptyGitOpsMocks(ds)

	tmpFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = tmpFile.WriteString(`
controls:
queries:
agent_options:
labels:
  - name: lbl-a
    description: A
    label_membership_type: dynamic
    query: SELECT 1
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: GitOps Test
  secrets:
policies:
  - name: premium-policy
    description: uses premium scope
    query: SELECT 1
    resolution: ""
    platform: linux
    labels_exclude_all:
      - lbl-a
`)
	require.NoError(t, err)

	// labels_exclude_all is a Premium-only scope for policies; a free-tier apply
	// is rejected with a friendly pre-flight error before any policy is created.
	_, err = runAppNoChecks([]string{"gitops", "-f", tmpFile.Name()})
	require.Error(t, err)
	require.ErrorContains(t, err, "premium-policy")
	require.ErrorContains(t, err, "labels_exclude_all")
	require.ErrorContains(t, err, "Fleet Premium")
}

func TestGitOpsScriptsLogging(t *testing.T) {
	// Cannot run t.Parallel() because SetupFullGitOpsPremiumServer sets env vars.
	ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

	// Echo back a ScriptResponse for each input script so the real-run no-team
	// log line reflects the count of scripts sent to the server. (In dry-run,
	// the service short-circuits before reaching this mock.)
	ds.BatchSetScriptsFunc = func(ctx context.Context, tmID *uint, scripts []*fleet.Script) ([]fleet.ScriptResponse, error) {
		responses := make([]fleet.ScriptResponse, len(scripts))
		for i, s := range scripts {
			responses[i] = fleet.ScriptResponse{ID: uint(i + 1), Name: s.Name, TeamID: s.TeamID} //nolint:gosec // dismiss G115
		}
		return responses, nil
	}

	// No labels — keep the test focused on scripts.
	ds.GetLabelSpecsFunc = func(ctx context.Context, filter fleet.TeamFilter) ([]*fleet.LabelSpec, error) {
		return nil, nil
	}

	tmpDir := t.TempDir()
	scriptPath := filepath.Join(tmpDir, "script.sh")
	require.NoError(t, os.WriteFile(scriptPath, []byte(`echo "hello"`), 0o644))

	globalPath := filepath.Join(tmpDir, "global.yml")
	require.NoError(t, os.WriteFile(globalPath, []byte(`
controls:
  scripts:
    - path: ./script.sh
queries:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: $FLEET_SERVER_URL
  org_info:
    contact_url: https://example.com/contact
    org_name: $ORG_NAME
  secrets:
    - secret: globalSecret
software:
`), 0o644))

	teamPath := filepath.Join(tmpDir, "team.yml")
	require.NoError(t, os.WriteFile(teamPath, []byte(`
name: $TEST_TEAM_NAME
settings:
  secrets:
    - secret: team-secret
agent_options:
controls:
  scripts:
    - path: ./script.sh
policies:
queries:
software:
`), 0o644))

	// Dry run.
	logs := runAppForTest(t, []string{"gitops", "-f", globalPath, "-f", teamPath, "--dry-run"})
	assert.Contains(t, logs, "[+] would've applied 1 script\n")
	assert.Contains(t, logs, fmt.Sprintf("[+] would've applied 1 script for fleet %s\n", teamName))

	// Real run.
	logs = runAppForTest(t, []string{"gitops", "-f", globalPath, "-f", teamPath})
	assert.Contains(t, logs, "[+] applied 1 script\n")
	assert.Contains(t, logs, fmt.Sprintf("[+] applied 1 script for fleet %s\n", teamName))
}

// gitopsModeYamlSetup wires up the minimum-viable mocks needed to run the
// gitops apply through the AppConfig PATCH path for the
// `org_settings.gitops` YAML control tests. It seeds the existing AppConfig
// (so PATCH-merge has something to merge against) and captures both the
// saved AppConfig and the activities emitted.
func gitopsModeYamlSetup(t *testing.T, tier string, seed fleet.GitOpsConfig) (savedAppConfig **fleet.AppConfig, activities *[]activity_api.ActivityDetails) {
	t.Helper()
	t.Setenv("FLEET_SERVER_URL", "https://fleet.example.com")
	t.Setenv("ORG_NAME", "GitOps Mode YAML Test")

	license := &fleet.LicenseInfo{Tier: tier}
	if tier == fleet.TierPremium {
		license.Expiration = time.Now().Add(24 * time.Hour)
	}

	opts := &service.TestServerOpts{
		License:       license,
		KeyValueStore: testing_utils.NewMemKeyValueStore(),
	}
	_, ds := testing_utils.RunServerWithMockedDS(t, opts)
	setupEmptyGitOpsMocks(ds)

	captured := &fleet.AppConfig{}
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		cfg := &fleet.AppConfig{}
		cfg.GitOpsConfig = seed
		return cfg, nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error {
		captured = config
		return nil
	}

	var emitted []activity_api.ActivityDetails
	var emittedMu sync.Mutex
	opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, activity activity_api.ActivityDetails) error {
		emittedMu.Lock()
		defer emittedMu.Unlock()
		emitted = append(emitted, activity)
		return nil
	}

	out := &captured
	return out, &emitted
}

// writeGitOpsYamlWithGitops writes a minimal global gitops YAML to a temp
// file and returns the path. The provided `gitopsBlock` is inserted under
// `org_settings.gitops`. Pass an empty string to omit the block entirely.
func writeGitOpsYamlWithGitops(t *testing.T, gitopsBlock string) string {
	t.Helper()
	tmpFile, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)

	body := `
controls:
queries:
policies:
agent_options:
org_settings:
  server_settings:
    server_url: $FLEET_SERVER_URL
  org_info:
    contact_url: https://example.com/contact
    org_name: ${ORG_NAME}
  secrets:
GITOPS_BLOCK_PLACEHOLDER
software:
`
	if gitopsBlock != "" {
		body = strings.Replace(body, "GITOPS_BLOCK_PLACEHOLDER\n", "  gitops:\n"+gitopsBlock, 1)
	} else {
		body = strings.Replace(body, "GITOPS_BLOCK_PLACEHOLDER\n", "", 1)
	}
	_, err = tmpFile.WriteString(body)
	require.NoError(t, err)
	require.NoError(t, tmpFile.Close())
	return tmpFile.Name()
}

func TestGitOpsModeYamlAppliesAndPreserves(t *testing.T) {
	// Cannot t.Parallel() — uses t.Setenv.

	t.Run("YAML sets mode and url; server picks them up", func(t *testing.T) {
		savedAppConfigPtr, _ := gitopsModeYamlSetup(t, fleet.TierPremium, fleet.GitOpsConfig{})
		yml := writeGitOpsYamlWithGitops(t, "    gitops_mode_enabled: true\n    repository_url: https://github.com/example/fleet-config\n")

		_ = runAppForTest(t, []string{"gitops", "-f", yml})

		saved := *savedAppConfigPtr
		assert.True(t, saved.GitOpsConfig.GitopsModeEnabled)
		assert.Equal(t, "https://github.com/example/fleet-config", saved.GitOpsConfig.RepositoryURL)
	})

	t.Run("YAML omitting gitops resets stored mode and url", func(t *testing.T) {
		seed := fleet.GitOpsConfig{
			GitopsModeEnabled: true,
			RepositoryURL:     "https://prior.example.com",
		}
		savedAppConfigPtr, _ := gitopsModeYamlSetup(t, fleet.TierPremium, seed)
		yml := writeGitOpsYamlWithGitops(t, "")

		_ = runAppForTest(t, []string{"gitops", "-f", yml})

		saved := *savedAppConfigPtr
		assert.False(t, saved.GitOpsConfig.GitopsModeEnabled)
		assert.Empty(t, saved.GitOpsConfig.RepositoryURL)
	})

	t.Run("YAML omitting gitops preserves exceptions", func(t *testing.T) {
		seed := fleet.GitOpsConfig{
			Exceptions: fleet.GitOpsExceptions{Labels: true, Software: true, Secrets: false},
		}
		savedAppConfigPtr, _ := gitopsModeYamlSetup(t, fleet.TierPremium, seed)
		yml := writeGitOpsYamlWithGitops(t, "")

		_ = runAppForTest(t, []string{"gitops", "-f", yml})

		saved := *savedAppConfigPtr
		assert.True(t, saved.GitOpsConfig.Exceptions.Labels)
		assert.True(t, saved.GitOpsConfig.Exceptions.Software)
		assert.False(t, saved.GitOpsConfig.Exceptions.Secrets)
	})

	t.Run("YAML setting mode and url does not clobber stored exceptions", func(t *testing.T) {
		seed := fleet.GitOpsConfig{
			Exceptions: fleet.GitOpsExceptions{Labels: true, Software: true, Secrets: false},
		}
		savedAppConfigPtr, _ := gitopsModeYamlSetup(t, fleet.TierPremium, seed)
		yml := writeGitOpsYamlWithGitops(t, "    gitops_mode_enabled: true\n    repository_url: https://github.com/example/fleet-config\n")

		_ = runAppForTest(t, []string{"gitops", "-f", yml})

		saved := *savedAppConfigPtr
		assert.True(t, saved.GitOpsConfig.GitopsModeEnabled)
		assert.Equal(t, "https://github.com/example/fleet-config", saved.GitOpsConfig.RepositoryURL)
		assert.True(t, saved.GitOpsConfig.Exceptions.Labels)
		assert.True(t, saved.GitOpsConfig.Exceptions.Software)
		assert.False(t, saved.GitOpsConfig.Exceptions.Secrets)
	})
}

func TestGitOpsModeYamlActivityEmission(t *testing.T) {
	// Cannot t.Parallel() — uses t.Setenv.

	countActivities := func(emitted []activity_api.ActivityDetails) (enabled, disabled int) {
		for _, a := range emitted {
			switch a.(type) {
			case fleet.ActivityTypeEnabledGitOpsMode:
				enabled++
			case fleet.ActivityTypeDisabledGitOpsMode:
				disabled++
			}
		}
		return
	}

	t.Run("flip false->true emits enabled_gitops_mode", func(t *testing.T) {
		_, activitiesPtr := gitopsModeYamlSetup(t, fleet.TierPremium, fleet.GitOpsConfig{})
		yml := writeGitOpsYamlWithGitops(t, "    gitops_mode_enabled: true\n    repository_url: https://github.com/example/fleet-config\n")

		_ = runAppForTest(t, []string{"gitops", "-f", yml})

		enabled, disabled := countActivities(*activitiesPtr)
		assert.Equal(t, 1, enabled)
		assert.Equal(t, 0, disabled)
	})

	t.Run("flip true->false emits disabled_gitops_mode", func(t *testing.T) {
		seed := fleet.GitOpsConfig{
			GitopsModeEnabled: true,
			RepositoryURL:     "https://prior.example.com",
		}
		_, activitiesPtr := gitopsModeYamlSetup(t, fleet.TierPremium, seed)
		yml := writeGitOpsYamlWithGitops(t, "    gitops_mode_enabled: false\n")

		_ = runAppForTest(t, []string{"gitops", "-f", yml})

		enabled, disabled := countActivities(*activitiesPtr)
		assert.Equal(t, 0, enabled)
		assert.Equal(t, 1, disabled)
	})

	t.Run("no-op YAML emits no gitops-mode activity", func(t *testing.T) {
		seed := fleet.GitOpsConfig{
			GitopsModeEnabled: true,
			RepositoryURL:     "https://github.com/example/fleet-config",
		}
		_, activitiesPtr := gitopsModeYamlSetup(t, fleet.TierPremium, seed)
		yml := writeGitOpsYamlWithGitops(t, "    gitops_mode_enabled: true\n    repository_url: https://github.com/example/fleet-config\n")

		_ = runAppForTest(t, []string{"gitops", "-f", yml})

		enabled, disabled := countActivities(*activitiesPtr)
		assert.Equal(t, 0, enabled)
		assert.Equal(t, 0, disabled)
	})
}

func TestGitOpsModeYamlFreeTierRejected(t *testing.T) {
	// Cannot t.Parallel() — uses t.Setenv.

	savedAppConfigPtr, _ := gitopsModeYamlSetup(t, fleet.TierFree, fleet.GitOpsConfig{})
	yml := writeGitOpsYamlWithGitops(t, "    gitops_mode_enabled: true\n    repository_url: https://github.com/example/fleet-config\n")

	_, err := runAppNoChecks([]string{"gitops", "-f", yml})
	require.Error(t, err)
	// The server-side validation in ModifyAppConfig is what flags this on free tier.
	require.ErrorContains(t, err, "missing or invalid license")
	// Saved AppConfig should not have been mutated since the PATCH was rejected.
	saved := *savedAppConfigPtr
	assert.False(t, saved.GitOpsConfig.GitopsModeEnabled)
}

func TestGitOpsSelfServiceCategoriesReconcile(t *testing.T) {
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}

	_, ds := testing_utils.RunServerWithMockedDS(t, &service.TestServerOpts{License: license, KeyValueStore: testing_utils.NewMemKeyValueStore()})
	setupEmptyGitOpsMocks(ds)
	setupDefaultTeamConfigMocks(ds)

	var (
		existing      []fleet.SoftwareCategory
		exceptions    fleet.GitOpsExceptions
		added         []string
		deleted       []uint
		listedTeamIDs []uint
		actions       []string // ordered "add"/"del" markers; only read by the first case
	)
	reset := func(e []fleet.SoftwareCategory, x fleet.GitOpsExceptions) {
		existing, exceptions, added, deleted, listedTeamIDs = e, x, nil, nil, nil
	}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{GitOpsConfig: fleet.GitOpsConfig{Exceptions: exceptions}}, nil
	}
	ds.ListTeamsFunc = func(ctx context.Context, _ fleet.TeamFilter, _ fleet.ListOptions) ([]*fleet.Team, error) {
		return []*fleet.Team{{ID: 1, Name: "Test Fleet"}}, nil
	}
	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		if name == "Test Fleet" {
			return &fleet.Team{ID: 1, Name: "Test Fleet"}, nil
		}
		return nil, &notFoundError{}
	}
	ds.TeamExistsFunc = func(ctx context.Context, id uint) (bool, error) { return id == 1, nil }
	ds.ListSoftwareCategoriesFunc = func(ctx context.Context, teamID uint) ([]fleet.SoftwareCategory, error) {
		listedTeamIDs = append(listedTeamIDs, teamID)
		return slices.Clone(existing), nil
	}
	ds.BatchNewSoftwareCategoriesFunc = func(ctx context.Context, teamID uint, names []string) error {
		added = append(added, names...)
		actions = append(actions, "add")
		return nil
	}
	ds.SoftwareCategoryFunc = func(ctx context.Context, id uint) (*fleet.SoftwareCategory, error) {
		for _, c := range existing {
			if c.ID == id {
				return &c, nil
			}
		}
		return nil, &notFoundError{}
	}
	ds.DeleteSoftwareCategoryFunc = func(ctx context.Context, id uint) error {
		deleted = append(deleted, id)
		actions = append(actions, "del")
		return nil
	}

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "script.sh"), []byte(`echo "hello"`), 0o600))

	teamYAML := func(body string) []string {
		path := filepath.Join(dir, "team.yml")
		require.NoError(t, os.WriteFile(path, []byte("name: Test Fleet\nsettings:\n  secrets:\n"+body), 0o600))
		return []string{"gitops", "-f", path}
	}
	unassignedYAML := func(body string) []string {
		globalPath := filepath.Join(dir, "global.yml")
		require.NoError(t, os.WriteFile(globalPath, []byte(`
controls:
queries:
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
    - secret: globalSecret
software:
`), 0o600))
		unassignedPath := filepath.Join(dir, "unassigned.yml")
		require.NoError(t, os.WriteFile(unassignedPath, []byte("name: Unassigned\ncontrols:\npolicies:\n"+body), 0o600))
		return []string{"gitops", "-f", globalPath, "-f", unassignedPath}
	}

	teamExisting := []fleet.SoftwareCategory{
		{ID: 100, Name: "🌎 Browsers", TeamID: 1},
		{ID: 101, Name: "🖥️ Productivity", TeamID: 1},
		{ID: 102, Name: "Stale Category", TeamID: 1},
	}
	noTeamExisting := []fleet.SoftwareCategory{
		{ID: 200, Name: "🌎 Browsers", TeamID: 0},
		{ID: 201, Name: "🖥️ Productivity", TeamID: 0},
		{ID: 202, Name: "Stale No-team Category", TeamID: 0},
	}

	// categories derived from software items reconcile: add new, keep existing,
	// delete stale, and all inserts run before any deletes (cascade safety).
	reset(teamExisting, fleet.GitOpsExceptions{})
	_, err := runAppNoChecks(teamYAML(`controls:
policies:
software:
  packages:
    - path: ./script.sh
      self_service: true
      categories:
        - "🌎 Browsers"
        - "💼 Engineering"
`))
	require.NoError(t, err)
	assert.Equal(t, []string{"💼 Engineering"}, added)
	assert.ElementsMatch(t, []uint{101, 102}, deleted)
	assert.Equal(t, []string{"add", "del", "del"}, actions, "all inserts must run before any deletes")

	// software present with no referenced categories deletes all categories.
	reset(teamExisting, fleet.GitOpsExceptions{})
	_, err = runAppNoChecks(teamYAML(`controls:
policies:
software:
  packages: []
`))
	require.NoError(t, err)
	assert.Empty(t, added)
	assert.ElementsMatch(t, []uint{100, 101, 102}, deleted)

	// With the `software:` key absent, software is still declaratively managed
	// (and cleared), so the fleet's categories are pruned too. This is distinct
	// from omitting an individual item's `categories:` field. The software
	// exception is covered in TestGitOpsSelfServiceCategoriesSoftwareException.
	reset(teamExisting, fleet.GitOpsExceptions{})
	_, err = runAppNoChecks(teamYAML(`controls:
policies:
`))
	require.NoError(t, err)
	assert.Empty(t, added)
	assert.ElementsMatch(t, []uint{100, 101, 102}, deleted)

	// legacy plain names are normalized to their canonical emoji form, so a
	// plain and emoji reference to the same default category collapse to one.
	reset(nil, fleet.GitOpsExceptions{})
	_, err = runAppNoChecks(teamYAML(`controls:
policies:
software:
  packages:
    - path: ./script.sh
      self_service: true
      categories:
        - "SECURITY"
        - "🔐 Security"
`))
	require.NoError(t, err)
	assert.Equal(t, []string{"🔐 Security"}, added)

	// no-team categories reconcile under team_id = 0.
	reset(noTeamExisting, fleet.GitOpsExceptions{})
	_, err = runAppNoChecks(unassignedYAML(`software:
  packages:
    - path: ./script.sh
      self_service: true
      categories:
        - "🌎 Browsers"
        - "💼 Engineering"
`))
	require.NoError(t, err)
	assert.Equal(t, []string{"💼 Engineering"}, added)
	assert.ElementsMatch(t, []uint{201, 202}, deleted)
	for _, id := range listedTeamIDs {
		assert.EqualValues(t, 0, id, "no-team reconcile must list categories on team 0")
	}

	// no-team software present with no referenced categories deletes all.
	reset(noTeamExisting, fleet.GitOpsExceptions{})
	_, err = runAppNoChecks(unassignedYAML(`software:
  packages: []
`))
	require.NoError(t, err)
	assert.Empty(t, added)
	assert.ElementsMatch(t, []uint{200, 201, 202}, deleted)
}

func TestSelfServiceCategoriesPruneSkipped(t *testing.T) {
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}

	_, ds := testing_utils.RunServerWithMockedDS(t, &service.TestServerOpts{License: license, KeyValueStore: testing_utils.NewMemKeyValueStore()})
	setupEmptyGitOpsMocks(ds)
	setupDefaultTeamConfigMocks(ds)

	var deleted []uint
	existing := []fleet.SoftwareCategory{{ID: 100, Name: "🌎 Browsers", TeamID: 1}, {ID: 102, Name: "Stale Category", TeamID: 1}}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{GitOpsConfig: fleet.GitOpsConfig{Exceptions: fleet.GitOpsExceptions{Software: true}}}, nil
	}
	ds.ListTeamsFunc = func(ctx context.Context, _ fleet.TeamFilter, _ fleet.ListOptions) ([]*fleet.Team, error) {
		return []*fleet.Team{{ID: 1, Name: "Test Fleet"}}, nil
	}
	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		if name == "Test Fleet" {
			return &fleet.Team{ID: 1, Name: "Test Fleet"}, nil
		}
		return nil, &notFoundError{}
	}
	ds.TeamExistsFunc = func(ctx context.Context, id uint) (bool, error) { return id == 1, nil }
	ds.ListSoftwareCategoriesFunc = func(ctx context.Context, teamID uint) ([]fleet.SoftwareCategory, error) {
		return slices.Clone(existing), nil
	}
	ds.SoftwareCategoryFunc = func(ctx context.Context, id uint) (*fleet.SoftwareCategory, error) {
		for _, c := range existing {
			if c.ID == id {
				return &c, nil
			}
		}
		return nil, &notFoundError{}
	}
	ds.DeleteSoftwareCategoryFunc = func(ctx context.Context, id uint) error {
		deleted = append(deleted, id)
		return nil
	}

	dir := t.TempDir()

	t.Run("software excepted from gitops", func(t *testing.T) {
		deleted = nil
		path := filepath.Join(dir, "exception.yml")
		require.NoError(t, os.WriteFile(path, []byte("name: Test Fleet\nsettings:\n  secrets:\ncontrols:\npolicies:\n"), 0o600))
		_, err := runAppNoChecks([]string{"gitops", "-f", path})
		require.NoError(t, err)
		assert.Empty(t, deleted)
	})

	t.Run("non-gitops apply", func(t *testing.T) {
		deleted = nil
		path := filepath.Join(dir, "apply.yml")
		require.NoError(t, os.WriteFile(path, []byte(`apiVersion: v1
kind: fleet
spec:
  fleet:
    name: Test Fleet
    secrets:
      - secret: AAA
`), 0o600))
		_, err := runAppNoChecks([]string{"apply", "-f", path})
		require.NoError(t, err)
		assert.Empty(t, deleted)
	})
}

func TestValidateGitOpsGroupEUA(t *testing.T) {
	t.Parallel()

	premium := &fleet.LicenseInfo{Tier: fleet.TierPremium}

	// Stored server state: pretend the IdP is fully configured (idp_name,
	// entity_id, and a metadata source all present).
	storedConfigured := &fleet.EnrichedAppConfig{
		AppConfig: fleet.AppConfig{
			MDM: fleet.MDM{
				EndUserAuthentication: fleet.MDMEndUserAuthentication{
					SSOProviderSettings: fleet.SSOProviderSettings{
						EntityID:    "fleet",
						IDPName:     "Okta",
						MetadataURL: "https://idp.example.com/metadata",
					},
				},
			},
		},
	}
	storedConfigured.License = premium
	storedEmpty := &fleet.EnrichedAppConfig{AppConfig: fleet.AppConfig{}}
	storedEmpty.License = premium

	// listTeams stubs.
	noTeams := func(string) ([]fleet.Team, error) { return nil, nil }
	teamWithEUA := func(name string) func(string) ([]fleet.Team, error) {
		return func(string) ([]fleet.Team, error) {
			tm := fleet.Team{Name: name}
			tm.Config.MDM.MacOSSetup.EnableEndUserAuthentication = true
			return []fleet.Team{tm}, nil
		}
	}

	// Helpers that build a parsed GitOps config with the bits we need.
	globalConfig := func(orgSettings map[string]any) ConfigFile {
		return ConfigFile{
			Filename:       "default.yml",
			IsGlobalConfig: true,
			Config: &spec.GitOps{
				OrgSettings: orgSettings,
			},
		}
	}
	// completeIdP is the org_settings.mdm shape for a fully-configured IdP.
	completeIdP := map[string]any{
		"mdm": map[string]any{
			"end_user_authentication": map[string]any{
				"idp_name":     "Okta",
				"entity_id":    "fleet",
				"metadata_url": "https://idp.example.com/metadata",
			},
		},
	}
	teamConfigNamed := func(filename, teamName string, euaEnabled bool) ConfigFile {
		cf := ConfigFile{
			Filename:       filename,
			IsGlobalConfig: false,
			Config: &spec.GitOps{
				TeamName: &teamName,
			},
		}
		if euaEnabled {
			cf.Config.Controls.MacOSSetup = &fleet.GitOpsMacOSSetup{EnableEndUserAuthentication: true}
		}
		return cf
	}
	teamConfig := func(filename string, euaEnabled bool) ConfigFile {
		return teamConfigNamed(filename, "TeamA", euaEnabled)
	}

	t.Run("no EUA enabled anywhere is accepted", func(t *testing.T) {
		err := validateGitOpsGroupEUA([]ConfigFile{teamConfig("teams/a.yml", false)}, storedEmpty, noTeams, false)
		assert.NoError(t, err)
	})

	t.Run("team enables EUA, stored has IdP, no global file: accepted", func(t *testing.T) {
		err := validateGitOpsGroupEUA([]ConfigFile{teamConfig("teams/a.yml", true)}, storedConfigured, noTeams, false)
		assert.NoError(t, err)
	})

	t.Run("team enables EUA, stored has no IdP, no global file: rejected", func(t *testing.T) {
		err := validateGitOpsGroupEUA([]ConfigFile{teamConfig("teams/a.yml", true)}, storedEmpty, noTeams, false)
		require.Error(t, err)
		require.ErrorContains(t, err, "teams/a.yml")
		require.ErrorContains(t, err, "enable_end_user_authentication is true but the IdP is not fully configured")
	})

	t.Run("team enables EUA, global file adds complete IdP: accepted", func(t *testing.T) {
		err := validateGitOpsGroupEUA([]ConfigFile{globalConfig(completeIdP), teamConfig("teams/a.yml", true)}, storedEmpty, noTeams, false)
		assert.NoError(t, err)
	})

	t.Run("team enables EUA, global file adds IdP missing entity_id: rejected", func(t *testing.T) {
		// idp_name + metadata_url but no entity_id is not a complete IdP.
		global := globalConfig(map[string]any{
			"mdm": map[string]any{
				"end_user_authentication": map[string]any{
					"idp_name":     "Okta",
					"metadata_url": "https://idp.example.com/metadata",
				},
			},
		})
		err := validateGitOpsGroupEUA([]ConfigFile{global, teamConfig("teams/a.yml", true)}, storedEmpty, noTeams, false)
		require.Error(t, err)
		require.ErrorContains(t, err, "teams/a.yml")
	})

	t.Run("team enables EUA, global file omits IdP, stored has IdP: rejected (overwrite clears)", func(t *testing.T) {
		// Global file in this run with no mdm.end_user_authentication block means
		// overwrite mode would clear the stored IdP. With EUA enabled somewhere,
		// that's the lockout scenario.
		global := globalConfig(map[string]any{})
		err := validateGitOpsGroupEUA([]ConfigFile{global, teamConfig("teams/a.yml", true)}, storedConfigured, noTeams, false)
		require.Error(t, err)
		require.ErrorContains(t, err, "teams/a.yml")
	})

	t.Run("global file enables EUA at no-team and has complete IdP: accepted", func(t *testing.T) {
		global := globalConfig(completeIdP)
		global.Config.Controls.MacOSSetup = &fleet.GitOpsMacOSSetup{EnableEndUserAuthentication: true}
		err := validateGitOpsGroupEUA([]ConfigFile{global}, storedEmpty, noTeams, false)
		assert.NoError(t, err)
	})

	t.Run("global file enables EUA at no-team and has empty IdP: rejected", func(t *testing.T) {
		// This is the original issue #43371 scenario — `fleetctl generate-gitops`
		// emits `metadata: # TODO: ...` which parses to empty, plus the user
		// (perhaps inadvertently) has EUA enabled at no-team.
		global := globalConfig(map[string]any{
			"mdm": map[string]any{
				"end_user_authentication": map[string]any{
					"idp_name":     "Okta",
					"entity_id":    "fleet",
					"metadata":     "",
					"metadata_url": "",
				},
			},
		})
		global.Config.Controls.MacOSSetup = &fleet.GitOpsMacOSSetup{EnableEndUserAuthentication: true}
		err := validateGitOpsGroupEUA([]ConfigFile{global}, storedConfigured, noTeams, false)
		require.Error(t, err)
		require.ErrorContains(t, err, "default.yml")
	})

	t.Run("global-only run degrades IdP while a stored team keeps EUA on: rejected (#43371)", func(t *testing.T) {
		// The reported lockout: a global-only run keeps idp_name/entity_id but
		// blanks metadata/metadata_url (so the server's IsEmpty() guard is
		// dodged), while a team not in this run still has EUA enabled.
		global := globalConfig(map[string]any{
			"mdm": map[string]any{
				"end_user_authentication": map[string]any{
					"idp_name":     "Okta",
					"entity_id":    "fleet",
					"metadata":     "",
					"metadata_url": "",
				},
			},
		})
		err := validateGitOpsGroupEUA([]ConfigFile{global}, storedConfigured, teamWithEUA("Workstations"), false)
		require.Error(t, err)
		require.ErrorContains(t, err, "Workstations")
		require.ErrorContains(t, err, "has end user authentication enabled")
	})

	t.Run("global-only run degrades IdP, stored team keeps EUA, but --delete-other-fleets is set: accepted", func(t *testing.T) {
		// Same shape as the #43371 case above, but with --delete-other-fleets the
		// omitted team will be deleted, so it can't lock anyone out. The stored-team
		// lookup must be skipped: ListTeams must not be consulted.
		global := globalConfig(map[string]any{
			"mdm": map[string]any{
				"end_user_authentication": map[string]any{
					"idp_name":     "Okta",
					"entity_id":    "fleet",
					"metadata":     "",
					"metadata_url": "",
				},
			},
		})
		listTeamsCalled := false
		listTeams := func(string) ([]fleet.Team, error) {
			listTeamsCalled = true
			tm := fleet.Team{Name: "Workstations"}
			tm.Config.MDM.MacOSSetup.EnableEndUserAuthentication = true
			return []fleet.Team{tm}, nil
		}
		err := validateGitOpsGroupEUA([]ConfigFile{global}, storedConfigured, listTeams, true)
		require.NoError(t, err)
		assert.False(t, listTeamsCalled, "ListTeams should not be consulted when --delete-other-fleets is set")
	})

	t.Run("global-only run degrades IdP but the team's in-run file disables EUA: accepted", func(t *testing.T) {
		global := globalConfig(map[string]any{
			"mdm": map[string]any{
				"end_user_authentication": map[string]any{
					"idp_name":     "Okta",
					"entity_id":    "fleet",
					"metadata":     "",
					"metadata_url": "",
				},
			},
		})
		// In-run file for the same team disables EUA; its value wins over stored.
		team := teamConfigNamed("teams/workstations.yml", "Workstations", false)
		err := validateGitOpsGroupEUA([]ConfigFile{global, team}, storedConfigured, teamWithEUA("Workstations"), false)
		assert.NoError(t, err)
	})

	t.Run("EUA disabled everywhere: stored IdP empty is fine", func(t *testing.T) {
		err := validateGitOpsGroupEUA([]ConfigFile{
			globalConfig(map[string]any{}),
			teamConfig("teams/a.yml", false),
		}, storedEmpty, noTeams, false)
		assert.NoError(t, err)
	})
}

func TestGetLabelUsagePolicyScopes(t *testing.T) {
	testCases := []struct {
		name            string
		policy          fleet.PolicySpec
		wantErrContains string
		wantLabels      []string // labels that must be tracked when no error is expected
	}{
		{
			name:       "include_any + exclude_any combined",
			policy:     fleet.PolicySpec{Name: "p", LabelsIncludeAny: []string{"a"}, LabelsExcludeAny: []string{"b"}},
			wantLabels: []string{"a", "b"},
		},
		{
			name:       "include_all + exclude_all combined",
			policy:     fleet.PolicySpec{Name: "p", LabelsIncludeAll: []string{"a"}, LabelsExcludeAll: []string{"b"}},
			wantLabels: []string{"a", "b"},
		},
		{
			name:            "two include scopes rejected",
			policy:          fleet.PolicySpec{Name: "p", LabelsIncludeAny: []string{"a"}, LabelsIncludeAll: []string{"b"}},
			wantErrContains: "at most one of labels_include_any or labels_include_all",
		},
		{
			name:            "two exclude scopes rejected",
			policy:          fleet.PolicySpec{Name: "p", LabelsExcludeAny: []string{"a"}, LabelsExcludeAll: []string{"b"}},
			wantErrContains: "at most one of labels_exclude_any or labels_exclude_all",
		},
		{
			name:            "overlap between include and exclude rejected",
			policy:          fleet.PolicySpec{Name: "p", LabelsIncludeAny: []string{"a"}, LabelsExcludeAll: []string{"a"}},
			wantErrContains: `label "a" cannot appear in both an include and an exclude list`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			usage, err := getLabelUsage(&spec.GitOps{
				Policies: []*spec.GitOpsPolicySpec{{PolicySpec: tc.policy}},
			})
			if tc.wantErrContains != "" {
				require.ErrorContains(t, err, tc.wantErrContains)
				return
			}
			require.NoError(t, err)
			// Both include and exclude labels must be tracked as in-use so a
			// referenced label can't be silently deleted.
			for _, l := range tc.wantLabels {
				require.Contains(t, usage, l)
			}
		})
	}
}

func TestGitOpsMicrosoftGraphCredentials(t *testing.T) {
	ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

	const (
		fleetServerURL = "https://fleet.example.com"
		orgName        = "Fleet GitOps Graph Test"
		tenantID       = "5b1fc5b6-9502-4cf9-90cf-d0b656eaf7a4"
		clientID       = "7f6b1665-51f5-48de-a9b6-ac17539583fb"
	)
	t.Setenv("FLEET_SERVER_URL", fleetServerURL)
	// The secret is supplied through ordinary GitOps env interpolation, not a $FLEET_SECRET_* variable: it never
	// leaves the server, so it is not a host-delivery variable.
	t.Setenv("WINDOWS_ENTRA_CLIENT_SECRET", "graph-secret-from-env")

	stored := map[string]*fleet.MicrosoftGraphCredential{}
	var deleted []string
	ds.ListMicrosoftGraphCredentialsFunc = func(ctx context.Context) ([]*fleet.MicrosoftGraphCredential, error) {
		out := make([]*fleet.MicrosoftGraphCredential, 0, len(stored))
		for _, c := range stored {
			out = append(out, c)
		}
		return out, nil
	}
	// Deletions are computed from the metadata read (which decrypts nothing), so both reads must be backed by the same
	// store or a removed key looks like "nothing was configured".
	ds.ListMicrosoftGraphCredentialMetadataFunc = func(ctx context.Context) ([]*fleet.MicrosoftGraphCredentialMetadata, error) {
		out := make([]*fleet.MicrosoftGraphCredentialMetadata, 0, len(stored))
		for _, c := range stored {
			out = append(out, &c.MicrosoftGraphCredentialMetadata)
		}
		return out, nil
	}
	ds.UpdateMicrosoftGraphCredentialInvalidAggregateFunc = func(ctx context.Context) error { return nil }
	ds.ReplaceMicrosoftGraphCredentialsFunc = func(ctx context.Context, upsert []*fleet.MicrosoftGraphCredential, deleteTenantIDs []string) error {
		for _, cred := range upsert {
			copied := *cred
			stored[cred.TenantID] = &copied
		}
		for _, tenantID := range deleteTenantIDs {
			delete(stored, tenantID)
			deleted = append(deleted, tenantID)
		}
		return nil
	}

	// The credential lives under org_settings, next to certificate_authorities and every other GitOps-managed
	// credential, not under controls.
	writeGlobalFile := func(extraOrgSettings string) string {
		f, err := os.CreateTemp(t.TempDir(), "*.yml")
		require.NoError(t, err)
		_, err = f.WriteString(fmt.Sprintf(`
controls:
  windows_mdm_enabled: true
queries:
policies:
agent_options:
org_settings:
%s
  server_settings:
    server_url: %s
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: %s
  secrets:
    - secret: globalSecret
software:
`, extraOrgSettings, fleetServerURL, orgName))
		require.NoError(t, err)
		require.NoError(t, f.Close())
		return f.Name()
	}

	globalFile := writeGlobalFile(fmt.Sprintf(`  microsoft_graph_credentials:
    - tenant_id: %s
      client_id: %s
      client_secret: $WINDOWS_ENTRA_CLIENT_SECRET`, tenantID, clientID))

	_ = runAppForTest(t, []string{"gitops", "-f", globalFile})

	require.Len(t, stored, 1)
	require.NotNil(t, stored[tenantID])
	require.Equal(t, clientID, stored[tenantID].ClientID)
	// The env var must be interpolated, not stored literally.
	require.Equal(t, "graph-secret-from-env", stored[tenantID].ClientSecret)

	// GitOps is declarative: re-applying without the key removes the credential.
	_ = runAppForTest(t, []string{"gitops", "-f", writeGlobalFile("")})
	require.Empty(t, stored)
	require.Equal(t, []string{tenantID}, deleted)
}

func TestGitOpsMicrosoftGraphCredentialsFreeTier(t *testing.T) {
	_, ds := testing_utils.RunServerWithMockedDS(t, &service.TestServerOpts{
		License:       &fleet.LicenseInfo{Tier: fleet.TierFree},
		KeyValueStore: testing_utils.NewMemKeyValueStore(),
	})
	setupEmptyGitOpsMocks(ds)
	t.Setenv("FLEET_SERVER_URL", "https://fleet.example.com")

	f, err := os.CreateTemp(t.TempDir(), "*.yml")
	require.NoError(t, err)
	_, err = f.WriteString(`
controls:
queries:
policies:
agent_options:
org_settings:
  microsoft_graph_credentials:
    - tenant_id: 5b1fc5b6-9502-4cf9-90cf-d0b656eaf7a4
      client_id: 7f6b1665-51f5-48de-a9b6-ac17539583fb
      client_secret: some-secret
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    contact_url: https://example.com/contact
    org_logo_url_dark_mode: ""
    org_logo_url_light_mode: ""
    org_name: Test
  secrets:
    - secret: globalSecret
software:
`)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	_, err = runAppNoChecks([]string{"gitops", "-f", f.Name()})
	require.Error(t, err)
	require.Contains(t, err.Error(), "Microsoft Graph credentials are available in Fleet Premium only",
		"the license branch must fire rather than surfacing the raw client error")
	require.Contains(t, err.Error(), filepath.Base(f.Name()), "the message must name the file being applied")
}

func TestGitOpsPolicyResendConfigurationProfile(t *testing.T) {
	const (
		macProfileUUID = "a-mac-profile-uuid"
		macProfileName = "Password policy - require 10 characters"
	)

	ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

	ds.ListMDMConfigProfilesFunc = func(
		ctx context.Context, teamID *uint, labelFilter fleet.MDMConfigProfileLabelFilter, opt fleet.ListOptions,
	) ([]*fleet.MDMConfigProfilePayload, *fleet.PaginationMetadata, error) {
		return []*fleet.MDMConfigProfilePayload{
			{ProfileUUID: macProfileUUID, TeamID: teamID, Name: macProfileName, Platform: "darwin"},
		}, &fleet.PaginationMetadata{}, nil
	}
	ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
		return map[string]uint{}, nil
	}

	var appliedSpecs []*fleet.PolicySpec
	ds.ApplyPolicySpecsFunc = func(ctx context.Context, authorID uint, specs []*fleet.PolicySpec) error {
		appliedSpecs = append(appliedSpecs, specs...)
		return nil
	}

	tmpDir := t.TempDir()
	profileContents, err := os.ReadFile("./testdata/gitops/lib/macos-password.mobileconfig")
	require.NoError(t, err)
	profilePath := filepath.Join(tmpDir, "password.mobileconfig")
	require.NoError(t, os.WriteFile(profilePath, profileContents, 0o600))

	teamYAMLPath := filepath.Join(tmpDir, "team.yml")
	require.NoError(t, os.WriteFile(teamYAMLPath, fmt.Appendf(nil, `
name: Resend Profile Team
settings:
  secrets:
    - secret: "ABC"
queries:
agent_options:
software:
controls:
  apple_settings:
    configuration_profiles:
      - path: %s
policies:
  - name: Resend policy
    query: "SELECT 1"
    platform: darwin
    resend_configuration_profile: %s
  - name: Plain policy
    query: "SELECT 2"
`, profilePath, macProfileName), 0o600))

	_, err = runAppNoChecks([]string{"gitops", "-f", teamYAMLPath})
	require.NoError(t, err)

	require.Len(t, appliedSpecs, 2)
	require.Equal(t, "Resend policy", appliedSpecs[0].Name)
	require.Equal(t, new(macProfileUUID), appliedSpecs[0].ProfileUUID)
	// A policy without the key sends an empty UUID, which unsets any profile
	// previously associated with it.
	require.Equal(t, "Plain policy", appliedSpecs[1].Name)
	require.Equal(t, new(""), appliedSpecs[1].ProfileUUID)
}

func TestGitOpsPolicyHidden(t *testing.T) {
	ds, _, _ := testing_utils.SetupFullGitOpsPremiumServer(t)

	ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
		return map[string]uint{}, nil
	}
	var appliedSpecs []*fleet.PolicySpec
	ds.ApplyPolicySpecsFunc = func(ctx context.Context, authorID uint, specs []*fleet.PolicySpec) error {
		appliedSpecs = append(appliedSpecs, specs...)
		return nil
	}

	tmpDir := t.TempDir()
	teamYAMLPath := filepath.Join(tmpDir, "team.yml")
	require.NoError(t, os.WriteFile(teamYAMLPath, []byte(`
name: Hidden Policy Team
settings:
  secrets:
    - secret: "ABC"
queries:
agent_options:
software:
controls:
policies:
  - name: Hidden policy
    query: "SELECT 1"
    hidden: true
  - name: Plain policy
    query: "SELECT 2"
`), 0o600))

	_, err := runAppNoChecks([]string{"gitops", "-f", teamYAMLPath})
	require.NoError(t, err)

	require.Len(t, appliedSpecs, 2)
	require.Equal(t, "Hidden policy", appliedSpecs[0].Name)
	require.True(t, appliedSpecs[0].Hidden)
	require.Equal(t, "Plain policy", appliedSpecs[1].Name)
	require.False(t, appliedSpecs[1].Hidden)

	// A hidden conditional access policy is rejected before anything is applied.
	appliedSpecs = nil
	require.NoError(t, os.WriteFile(teamYAMLPath, []byte(`
name: Hidden Policy Team
settings:
  secrets:
    - secret: "ABC"
queries:
agent_options:
software:
controls:
policies:
  - name: Hidden conditional access policy
    query: "SELECT 1"
    platform: darwin
    hidden: true
    conditional_access_enabled: true
`), 0o600))
	_, err = runAppNoChecks([]string{"gitops", "-f", teamYAMLPath})
	require.ErrorContains(t, err, `"hidden" and "conditional_access_enabled" cannot both be set`)
	require.Empty(t, appliedSpecs)
}

func TestGitOpsPatchPolicyOptions(t *testing.T) {
	var appliedSpecs []*fleet.PolicySpec
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(
		t, &service.TestServerOpts{
			License:       license,
			KeyValueStore: testing_utils.NewMemKeyValueStore(),
		},
	)
	setupEmptyGitOpsMocks(ds)

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			GitOpsConfig: fleet.GitOpsConfig{
				Exceptions: fleet.GitOpsExceptions{Labels: true, Secrets: true, Software: true},
			},
		}, nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, config *fleet.AppConfig) error { return nil }
	ds.GetMDMProfileChecksumsFunc = func(ctx context.Context, teamID uint) (*fleet.MDMProfileChecksums, error) {
		return &fleet.MDMProfileChecksums{}, nil
	}
	ds.BatchSetMDMProfilesFunc = func(
		ctx context.Context, tmID *uint, macProfiles []*fleet.MDMAppleConfigProfile, winProfiles []*fleet.MDMWindowsConfigProfile,
		macDecls []*fleet.MDMAppleDeclaration, androidProfiles []*fleet.MDMAndroidConfigProfile, vars []fleet.MDMProfileIdentifierFleetVariables,
	) (updates fleet.MDMProfilesUpdates, err error) {
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.BulkSetPendingMDMHostProfilesFunc = func(
		ctx context.Context, hostIDs []uint, teamIDs []uint, profileUUIDs []string, hostUUIDs []string,
	) (updates fleet.MDMProfilesUpdates, err error) {
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.ListTeamsFunc = func(ctx context.Context, filter fleet.TeamFilter, opt fleet.ListOptions) ([]*fleet.Team, error) {
		return []*fleet.Team{{ID: 1, Name: "Test Fleet"}}, nil
	}
	setupDefaultTeamConfigMocks(ds)
	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		if name == "Test Fleet" {
			return &fleet.Team{ID: 1, Name: "Test Fleet"}, nil
		}
		return nil, &notFoundError{}
	}
	ds.SaveTeamFunc = func(ctx context.Context, team *fleet.Team) (*fleet.Team, error) {
		return team, nil
	}
	ds.IsEnrollSecretAvailableFunc = func(ctx context.Context, secret string, isNew bool, teamID *uint) (bool, error) {
		return true, nil
	}
	ds.ApplyPolicySpecsFunc = func(ctx context.Context, authorID uint, specs []*fleet.PolicySpec) error {
		appliedSpecs = specs
		return nil
	}
	ds.ListSoftwareTitlesFunc = func(ctx context.Context, opt fleet.SoftwareTitleListOptions, tmFilter fleet.TeamFilter) ([]fleet.SoftwareTitleListResult, int, *fleet.PaginationMetadata, error) {
		if opt.TeamID == nil || *opt.TeamID != 1 {
			return nil, 0, nil, nil
		}
		return []fleet.SoftwareTitleListResult{
			{ID: 50, Name: "Maccy", HashSHA256: new("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"), Packages: []fleet.SoftwarePackageListItem{{Name: "maccy.pkg", HashSHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Platform: "darwin", FleetMaintainedAppID: new(uint(101))}}},
			{ID: 60, Name: "Slack", HashSHA256: new("cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"), Packages: []fleet.SoftwarePackageListItem{{Name: "slack.pkg", HashSHA256: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", Platform: "darwin", FleetMaintainedAppID: new(uint(102))}}},
			{ID: 70, Name: "Chrome", HashSHA256: new("dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"), Packages: []fleet.SoftwarePackageListItem{{Name: "chrome.pkg", HashSHA256: "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd", Platform: "darwin", FleetMaintainedAppID: new(uint(103))}}},
			{ID: 80, Name: "Firefox", HashSHA256: new("eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"), Packages: []fleet.SoftwarePackageListItem{{Name: "firefox.pkg", HashSHA256: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", Platform: "darwin", FleetMaintainedAppID: new(uint(104))}}},
		}, 4, nil, nil
	}
	ds.ListAvailableFleetMaintainedAppsFunc = func(ctx context.Context, teamID *uint, opt fleet.MaintainedAppListOptions) ([]fleet.MaintainedApp, *fleet.PaginationMetadata, error) {
		return []fleet.MaintainedApp{
			{ID: 101, Slug: "maccy/darwin"},
			{ID: 102, Slug: "slack/darwin"},
			{ID: 103, Slug: "google-chrome/darwin"},
			{ID: 104, Slug: "firefox/darwin"},
		}, nil, nil
	}

	tmpDir := t.TempDir()
	globalFile := filepath.Join(tmpDir, "default.yml")
	require.NoError(t, os.WriteFile(globalFile, []byte(`
org_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    org_name: Test
controls:
policies:
agent_options:
reports:
`), 0o644))
	teamFile := filepath.Join(tmpDir, "test-team.yml")
	require.NoError(t, os.WriteFile(teamFile, []byte(`
name: Test Fleet
policies:
  - name: Install software true policy
    type: patch
    fleet_maintained_app_slug: slack/darwin
    install_software: true
  - name: Install software other app policy
    type: patch
    fleet_maintained_app_slug: google-chrome/darwin
    install_software:
      fleet_maintained_app_slug: maccy/darwin
  - name: Force patch policy
    type: patch
    fleet_maintained_app_slug: firefox/darwin
    force_patch: true
agent_options:
reports:
`), 0o644))

	output, err := runAppNoChecks([]string{"gitops", "-f", globalFile, "-f", teamFile})
	require.NoError(t, err)
	outputText := output.String()
	require.Contains(t, outputText, `[!] The "policies.install_software" key is deprecated. Use "policies.force_patch" instead.`)

	softwareTitleIDsByPolicyName := make(map[string]uint, len(appliedSpecs))
	for _, spec := range appliedSpecs {
		softwareTitleIDsByPolicyName[spec.Name] = ptr.ValOrZero(spec.SoftwareTitleID)
	}
	// Set install_software: true, the policy should install its own app.
	require.Equal(t, uint(60), softwareTitleIDsByPolicyName["Install software true policy"])
	// Point the install_software object at a different app, the policy should install that app.
	require.Equal(t, uint(50), softwareTitleIDsByPolicyName["Install software other app policy"])
	// Set force_patch, the policy should install its own app.
	require.Equal(t, uint(80), softwareTitleIDsByPolicyName["Force patch policy"])
}

func TestGitOpsMicrosoftStoreAppScripts(t *testing.T) {
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(t, &service.TestServerOpts{License: license})
	setupEmptyGitOpsMocks(ds)

	writeFleet := func(t *testing.T, apps string) (string, string) {
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "scripts"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "scripts", "install.ps1"), []byte("Write-Host $FLEET_SECRET_STORE_SCRIPT"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "scripts", "query.yml"), []byte("- name: pre\n  query: SELECT 1;\n"), 0o644))
		path := filepath.Join(dir, "fleet.yml")
		require.NoError(t, os.WriteFile(path, []byte(`
name: Store apps
settings:
  secrets:
    - secret: "ABC"
reports:
policies:
agent_options:
controls:
software:
  app_store_apps:
`+apps), 0o644))
		return path, dir
	}

	t.Run("windows_scripts_parse_per_version", func(t *testing.T) {
		t.Setenv("FLEET_SECRET_STORE_SCRIPT", "value")
		path, dir := writeFleet(t, `    - app_store_id: "9plm9xgg6vks"
      platform: windows
      versions:
        - name: Production
          install_script:
            path: ./scripts/install.ps1
          pre_install_query:
            path: ./scripts/query.yml
        - name: Test
`)
		appConfig := &fleet.EnrichedAppConfig{}
		appConfig.License = license
		parsed, err := spec.GitOpsFromFile(path, dir, appConfig, func(string, ...any) {}, spec.GitOpsOptions{RootDir: dir})
		require.NoError(t, err)
		require.Len(t, parsed.Software.AppStoreApps, 1)
		app := parsed.Software.AppStoreApps[0]
		require.Equal(t, "9plm9xgg6vks", app.AppStoreID)
		require.Len(t, app.Versions, 2)
		require.Equal(t, filepath.Join(dir, "scripts", "install.ps1"), app.Versions[0].InstallScript.Path)
		require.Equal(t, filepath.Join(dir, "scripts", "query.yml"), app.Versions[0].PreInstallQuery.Path)
		require.Empty(t, app.Versions[1].InstallScript.Path)
		require.Equal(t, "value", parsed.FleetSecrets["FLEET_SECRET_STORE_SCRIPT"])
	})

	cases := []struct {
		name     string
		apps     string
		expected string
	}{
		{
			name: "store_id_without_platform",
			apps: `    - app_store_id: "9PLM9XGG6VKS"
`,
			expected: `Couldn't apply (app_store_id "9PLM9XGG6VKS"). platform is required for Microsoft Store apps.`,
		},
		{
			name: "script_on_ios",
			apps: `    - app_store_id: "1091189122"
      platform: ios
      install_script:
        path: ./scripts/install.ps1
`,
			expected: `Couldn't apply (app_store_id "1091189122"). install_script isn't supported for iOS apps, because scripts aren't supported on mobile.`,
		},
		{
			name: "query_on_macos_version",
			apps: `    - app_store_id: "1091189122"
      platform: darwin
      versions:
        - name: Production
          pre_install_query:
            path: ./scripts/query.yml
`,
			expected: `Couldn't apply (app_store_id "1091189122"). pre_install_query isn't supported for macOS App Store apps. To customize how a macOS app installs and uninstalls, add it as a custom package (packages) or Fleet-maintained app (fleet_maintained_apps) instead.`,
		},
		{
			name: "configuration_on_windows",
			apps: `    - app_store_id: "9PLM9XGG6VKS"
      platform: windows
      configuration:
        path: ./config.json
`,
			expected: `Couldn't apply (app_store_id "9PLM9XGG6VKS"). Microsoft Store apps don't support configurations.`,
		},
		{
			name: "location_on_windows",
			apps: `    - app_store_id: "9PLM9XGG6VKS"
      platform: windows
      location: ca
`,
			expected: `Couldn't apply (app_store_id "9PLM9XGG6VKS"). location isn't supported for Microsoft Store apps.`,
		},
		{
			name: "app_level_script_next_to_versions",
			apps: `    - app_store_id: "9PLM9XGG6VKS"
      platform: windows
      uninstall_script:
        path: ./scripts/install.ps1
      versions:
        - name: Production
`,
			expected: `self_service, labels, categories, configuration, auto-update settings, scripts, and queries can be specified only in each version when the app has versions.`,
		},
		{
			name: "missing_script_file",
			apps: `    - app_store_id: "9PLM9XGG6VKS"
      platform: windows
      post_install_script:
        path: ./scripts/missing.ps1
`,
			expected: `Couldn't apply (app_store_id "9PLM9XGG6VKS"). Unable to read post_install_script file {missing}.`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path, dir := writeFleet(t, c.apps)
			_, err := runAppNoChecks([]string{"gitops", "-f", path, "--dry-run"})
			require.ErrorContains(t, err, strings.ReplaceAll(c.expected, "{missing}", filepath.Join(dir, "scripts", "missing.ps1")))
		})
	}

	t.Run("scripts_on_tvos_report_each_field", func(t *testing.T) {
		path, _ := writeFleet(t, `    - app_store_id: "1091189122"
      platform: tvos
      install_script:
        path: ./scripts/install.ps1
      uninstall_script:
        path: ./scripts/install.ps1
`)
		_, err := runAppNoChecks([]string{"gitops", "-f", path, "--dry-run"})
		require.ErrorContains(t, err, `Couldn't apply (app_store_id "1091189122"). install_script isn't supported for tvOS apps, because scripts aren't supported on Apple TV.`)
		require.ErrorContains(t, err, `Couldn't apply (app_store_id "1091189122"). uninstall_script isn't supported for tvOS apps, because scripts aren't supported on Apple TV.`)
	})
}

func TestGitOpsRedactsExpandedSecretsInOutput(t *testing.T) {
	// Cannot t.Parallel() — RunServerWithMockedDS sets environment variables.
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ds := testing_utils.RunServerWithMockedDS(t, &service.TestServerOpts{
		License:       license,
		KeyValueStore: testing_utils.NewMemKeyValueStore(),
	})
	setupEmptyGitOpsMocks(ds)
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{EnabledAndConfigured: true}}, nil
	}
	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) { return nil, &notFoundError{} }
	ds.TeamByFilenameFunc = func(ctx context.Context, filename string) (*fleet.Team, error) {
		return nil, &notFoundError{}
	}

	const secret = "FAKE-SECRET-139-e3b0c442"
	t.Setenv("FLEET_SECRET_X", secret)

	dir := t.TempDir()
	profile := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array/>
	<key>PayloadDisplayName</key>
	<string>Leaky</string>
	<key>PayloadIdentifier</key>
	<string>com.example.leaky</string>
	<key>PayloadType</key>
	<string>$FLEET_SECRET_X</string>
	<key>PayloadUUID</key>
	<string>5A1F2C4E-6B7D-4E8F-9A0B-1C2D3E4F5A6B</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
</dict>
</plist>`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "p.mobileconfig"), []byte(profile), 0o644))
	fleetFile := filepath.Join(dir, "fleet.yml")
	require.NoError(t, os.WriteFile(fleetFile, []byte(`name: Leaky Fleet
controls:
  apple_settings:
    configuration_profiles:
      - path: ./p.mobileconfig
reports:
policies:
agent_options:
software:
settings:
  secrets:
    - secret: enroll
`), 0o644))

	// Print the returned error the way cmd/fleetctl/main.go's exitErrHandler does.
	var stdout, stderr bytes.Buffer
	app := CreateApp(nil, &stdout, &stderr, func(c *cli.Context, err error) {
		if err != nil {
			_, _ = fmt.Fprintf(c.App.ErrWriter, "Error: %+v\n", err)
		}
	})
	args := []string{"", "gitops", "-f", fleetFile, "--dry-run"}
	StashRawArgs(app, args)
	require.Error(t, app.Run(args))

	out := stdout.String() + stderr.String()
	require.Contains(t, out, "skipping profile")
	require.Contains(t, out, "Couldn't edit apple_settings.configuration_profiles (p.mobileconfig): invalid PayloadType: [redacted]")
	require.NotContains(t, out, secret)
}
