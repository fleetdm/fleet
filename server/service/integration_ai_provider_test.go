package service

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The core suite runs on Fleet Free.
func (s *integrationTestSuite) TestAIProviderSettings() {
	t := s.T()
	s.aiProvider, s.aiProviderCheckedKeys = fakeAIProviderClient{}, nil
	t.Cleanup(func() {
		s.token = s.getTestAdminToken()
		s.patchAIProvider(t, `{"ai_provider":{"provider":""}}`, http.StatusOK)
	})

	storedConfigJSON := func() string {
		var raw string
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(t.Context(), q, &raw, "SELECT json_value FROM app_config_json")
		})
		return raw
	}
	lastCheckedKey := func() string {
		if len(s.aiProviderCheckedKeys) == 0 {
			return ""
		}
		return s.aiProviderCheckedKeys[len(s.aiProviderCheckedKeys)-1]
	}

	const key = "sk-ant-integration-key" //nolint:gosec // G101: test value, not a real credential
	body := `{"ai_provider":{"provider":"anthropic","api_key":"` + key + `","low_model":"claude-low","high_model":"claude-high"}}`

	// Only global admins can change it.
	for _, user := range []string{"user1", "user2"} {
		s.setTokenForTest(t, testUsers[user].Email, testUsers[user].PlaintextPassword)
		s.patchAIProvider(t, body, http.StatusForbidden)
	}
	require.Empty(t, s.aiProviderCheckedKeys)

	s.token = s.getTestAdminToken()
	resp := s.patchAIProvider(t, body, http.StatusOK)
	require.NotContains(t, string(resp), key)
	require.Equal(t, []string{key}, s.aiProviderCheckedKeys)
	require.NotContains(t, storedConfigJSON(), key)

	want := fleet.AIProviderSettings{
		Provider: fleet.AIProviderAnthropic,
		APIKey:   fleet.MaskedPassword,
		LowModel: "claude-low", HighModel: "claude-high",
	}
	require.Equal(t, want, s.getAIProvider(t))
	// The cached admin token isn't used through setTokenForTest: a logout in another test resets only the former.
	for _, user := range []string{"user1", "user2"} {
		s.setTokenForTest(t, testUsers[user].Email, testUsers[user].PlaintextPassword)
		require.Equal(t, want, s.getAIProvider(t), user)
	}
	s.token = s.getTestAdminToken()

	// The stored key is decrypted for a check of a changed model.
	s.patchAIProvider(t, `{"ai_provider":{"high_model":"claude-higher"}}`, http.StatusOK)
	require.Equal(t, []string{key, key}, s.aiProviderCheckedKeys)
	require.Equal(t, "claude-higher", s.getAIProvider(t).HighModel)

	// A failed check is a 422 on the contract's field.
	s.aiProvider.err = &llm.Error{Category: llm.CategoryInvalidKey}
	resp = s.patchAIProvider(t, `{"ai_provider":{"api_key":"sk-ant-bad"}}`, http.StatusUnprocessableEntity)
	require.Equal(t, map[string]string{"ai_provider.api_key": aiProviderReasonInvalidKey}, validationErrors(t, resp))
	s.aiProvider.err = nil

	// A stored key that can't be decrypted, after a private key change, is replaced by a new one.
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(t.Context(), "UPDATE mdm_config_assets SET value = RANDOM_BYTES(64) WHERE name = ? AND deleted_at IS NULL", fleet.MDMAssetAIProviderAPIKey)
		return err
	})
	resp = s.patchAIProvider(t, `{"ai_provider":{"high_model":"claude-high"}}`, http.StatusUnprocessableEntity)
	require.Equal(t, map[string]string{"ai_provider.api_key": aiProviderReasonKeyRequired}, validationErrors(t, resp))
	const newKey = "sk-ant-integration-key-2" //nolint:gosec // G101: test value, not a real credential
	s.patchAIProvider(t, `{"ai_provider":{"api_key":"`+newKey+`"}}`, http.StatusOK)
	require.Equal(t, newKey, lastCheckedKey())
	s.patchAIProvider(t, `{"ai_provider":{"high_model":"claude-high"}}`, http.StatusOK)
	require.Equal(t, newKey, lastCheckedKey(), "the new key is stored and readable")

	// Clearing removes the key, so setting the provider again needs a new one.
	s.patchAIProvider(t, `{"ai_provider":{"provider":""}}`, http.StatusOK)
	require.Equal(t, fleet.AIProviderSettings{}, s.getAIProvider(t))
	resp = s.patchAIProvider(t, `{"ai_provider":{"provider":"anthropic","low_model":"claude-low","high_model":"claude-high"}}`, http.StatusUnprocessableEntity)
	require.Equal(t, map[string]string{"ai_provider.api_key": aiProviderReasonKeyRequired}, validationErrors(t, resp))

	require.Equal(t, []string{
		`changed_ai_provider {"provider":"anthropic"}`,
		`edited_custom_ai_provider {"provider":"anthropic"}`,
		`edited_custom_ai_provider {"provider":"anthropic"}`,
		`edited_custom_ai_provider {"provider":"anthropic"}`,
		`changed_ai_provider {"provider":"fleet"}`,
	}, s.latestAIProviderActivities(t, 5))
}

func (s *integrationEnterpriseTestSuite) TestAIProviderSettingsGitOpsUser() {
	t := s.T()
	s.aiProvider, s.aiProviderCheckedKeys = fakeAIProviderClient{}, nil
	t.Cleanup(func() {
		s.token = s.getTestAdminToken()
		s.patchAIProvider(t, `{"ai_provider":{"provider":""}}`, http.StatusOK)
	})

	user := &fleet.User{Name: "gitops ai provider", Email: "gitops-ai-provider@example.com", GlobalRole: new(fleet.RoleGitOps)}
	require.NoError(t, user.SetPassword(test.GoodPassword, 10, 10))
	_, err := s.ds.NewUser(t.Context(), user)
	require.NoError(t, err)
	s.setTokenForTest(t, user.Email, test.GoodPassword)

	const key = "sk-ant-gitops-key" //nolint:gosec // G101: test value, not a real credential
	resp := s.patchAIProvider(t, `{"ai_provider":{"provider":"anthropic","api_key":"`+key+`","low_model":"claude-low","high_model":"claude-high"}}`, http.StatusOK)
	require.NotContains(t, string(resp), key)
	require.Equal(t, []string{key}, s.aiProviderCheckedKeys)

	s.token = s.getTestAdminToken()
	require.Equal(t, fleet.AIProviderSettings{
		Provider: fleet.AIProviderAnthropic,
		APIKey:   fleet.MaskedPassword,
		LowModel: "claude-low", HighModel: "claude-high",
	}, s.getAIProvider(t))
	require.Equal(t, []string{`changed_ai_provider {"provider":"anthropic"}`}, s.latestAIProviderActivities(t, 1))
}

// patchAIProvider sends a raw PATCH /config body as the suite's current user, and returns the response body.
func (ts *withServer) patchAIProvider(t *testing.T, body string, wantStatus int) []byte {
	resp := ts.DoRaw(http.MethodPatch, "/api/latest/fleet/config", []byte(body), wantStatus)
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return respBody
}

// getAIProvider is ai_provider as the suite's current user reads it.
func (ts *withServer) getAIProvider(t *testing.T) fleet.AIProviderSettings {
	var resp struct {
		AIProvider fleet.AIProviderSettings `json:"ai_provider"`
	}
	ts.DoJSON(http.MethodGet, "/api/latest/fleet/config", nil, http.StatusOK, &resp)
	return resp.AIProvider
}

// latestAIProviderActivities is the last n AI provider activities, oldest first, as "type details".
func (ts *withServer) latestAIProviderActivities(t *testing.T, n int) []string {
	var resp struct {
		Activities []struct {
			Type    string          `json:"type"`
			Details json.RawMessage `json:"details"`
		} `json:"activities"`
	}
	ts.DoJSON(http.MethodGet, "/api/latest/fleet/activities", nil, http.StatusOK, &resp, "order_key", "id", "order_direction", "desc", "per_page", "20")
	var activities []string
	for _, a := range resp.Activities {
		if !strings.HasSuffix(a.Type, "_ai_provider") {
			continue
		}
		var details bytes.Buffer
		require.NoError(t, json.Compact(&details, a.Details))
		activities = append(activities, a.Type+" "+details.String())
		if len(activities) == n {
			break
		}
	}
	slices.Reverse(activities)
	return activities
}

// validationErrors is a 422 response's reasons by field.
func validationErrors(t *testing.T, body []byte) map[string]string {
	var resp struct {
		Errors []struct {
			Name   string `json:"name"`
			Reason string `json:"reason"`
		} `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(body, &resp))
	errs := map[string]string{}
	for _, e := range resp.Errors {
		errs[e.Name] = e.Reason
	}
	return errs
}

func TestIntegrationsAIProviderGeneration(t *testing.T) {
	ds, dbConns := mysqltest.CreateNamedMySQLDSWithConns(t, t.Name())
	cfg := config.TestConfig()
	cfg.Server.PrivateKey = strings.Repeat("k", 32)
	fleetdmCom := newFakeConfigProfileGenerator(t)
	generator := &fakeAIProfileGenerator{}
	var madeWithKeys []string
	_, server := RunServerForTestsWithDS(t, ds, &TestServerOpts{
		FleetConfig: &cfg,
		DBConns:     dbConns,
		AIProviderClient: func(llm.Provider, string) (llm.Client, error) {
			return &fakeAIProviderClient{}, nil
		},
		AIProfileGenerator: func(_ fleet.AIProviderSettings, key string) (fleet.AIProfileGenerator, error) {
			madeWithKeys = append(madeWithKeys, key)
			return generator, nil
		},
	})

	appConfig, err := ds.AppConfig(t.Context())
	require.NoError(t, err)
	appConfig.OrgInfo.OrgName = "Fleet"
	appConfig.ServerSettings.ServerURL = server.URL
	require.NoError(t, ds.SaveAppConfig(t.Context(), appConfig))

	token := GetToken(t, testUsers["admin1"].Email, testUsers["admin1"].PlaintextPassword, server.URL)
	do := func(path, body string, wantStatus int) map[string]any {
		req, err := http.NewRequest(http.MethodPost, server.URL+path, bytes.NewBufferString(body))
		if path == "/api/latest/fleet/config" {
			req.Method = http.MethodPatch
		}
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		respBody, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, wantStatus, resp.StatusCode, string(respBody))
		var decoded map[string]any
		require.NoError(t, json.Unmarshal(respBody, &decoded))
		return decoded
	}

	const key = "sk-ant-generation-key" //nolint:gosec // G101: test value, not a real credential
	do("/api/latest/fleet/config", `{"ai_provider":{"provider":"anthropic","api_key":"`+key+`","models":{"low":"claude-low","high":"claude-high"}}}`, http.StatusOK)
	// Set directly: turning Windows MDM on through the API needs its certificate.
	appConfig, err = ds.AppConfig(t.Context())
	require.NoError(t, err)
	appConfig.MDM.WindowsEnabledAndConfigured = true
	require.NoError(t, ds.SaveAppConfig(t.Context(), appConfig))

	syncML := `<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera</LocURI></Target><Meta><Format xmlns="syncml:metinf">int</Format></Meta><Data>0</Data></Item></Replace>`
	generator.profile = &fleet.AIGeneratedProfile{ProfileType: "csp", Profile: syncML, DeliveryNotes: "Notes."}
	resp := do("/api/latest/fleet/autofill/configuration_profile/content", `{"natural_language_instructions": "Turn off the camera", "platform": "windows"}`, http.StatusOK)
	assert.Equal(t, map[string]any{"type": "windows", "name": nil, "content": syncML, "delivery_notes": "Notes."}, resp)
	assert.Equal(t, []string{key}, madeWithKeys, "the stored key is decrypted for generation")

	generator.risks, generator.fix = "Risky.", "Fixed."
	resp = do("/api/latest/fleet/autofill/policy", `{"sql": "SELECT 1;"}`, http.StatusOK)
	assert.Equal(t, "Risky.", resp["description"])
	assert.Equal(t, "Fixed.", resp["resolution"])

	generator.err = &llm.Error{Category: llm.CategoryNoCredits, StatusCode: 400}
	resp = do("/api/latest/fleet/autofill/configuration_profile/name_description", `{"natural_language_instructions": "Turn off the camera", "platform": "windows"}`, http.StatusUnprocessableEntity)
	assert.Equal(t, fleet.AutofillConfigProfileNameDescriptionErrorMessage, resp["message"])
	assert.Equal(t, []any{map[string]any{"name": "ai_provider", "reason": fleet.AIProviderNoCreditsReason}}, resp["errors"])
	resp = do("/api/latest/fleet/autofill/policy", `{"sql": "SELECT 1;"}`, http.StatusUnprocessableEntity)
	assert.Equal(t, fleet.AutofillPolicyErrorMessage, resp["message"])
	assert.Equal(t, []any{map[string]any{"name": "ai_provider", "reason": fleet.AIProviderNoCreditsReason}}, resp["errors"])

	assert.Zero(t, fleetdmCom.calls.Load(), "nothing reaches fleetdm.com")
	assert.Zero(t, fleetdmCom.registrations.Load())
}
