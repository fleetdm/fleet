package service

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIntegrationsAIProvider(t *testing.T) {
	ds, dbConns := mysqltest.CreateNamedMySQLDSWithConns(t, t.Name())
	cfg := config.TestConfig()
	cfg.Server.PrivateKey = strings.Repeat("k", 32)
	client := &fakeAIProviderClient{}
	var checkedKeys []string
	_, server := RunServerForTestsWithDS(t, ds, &TestServerOpts{
		FleetConfig: &cfg,
		DBConns:     dbConns,
		AIProviderClient: func(_ llm.Provider, key string) (llm.Client, error) {
			checkedKeys = append(checkedKeys, key)
			return client, nil
		},
	})

	appConfig, err := ds.AppConfig(t.Context())
	require.NoError(t, err)
	appConfig.OrgInfo.OrgName = "Fleet"
	appConfig.ServerSettings.ServerURL = server.URL
	require.NoError(t, ds.SaveAppConfig(t.Context(), appConfig))

	tokens := map[string]string{}
	for name, user := range testUsers {
		tokens[name] = GetToken(t, user.Email, user.PlaintextPassword, server.URL)
	}
	do := func(user, method, path, body string, wantStatus int) []byte {
		req, err := http.NewRequest(method, server.URL+path, bytes.NewBufferString(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+tokens[user])
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		respBody, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, wantStatus, resp.StatusCode, string(respBody))
		return respBody
	}
	getAIProvider := func(user string) fleet.AIProviderSettings {
		var resp struct {
			AIProvider fleet.AIProviderSettings `json:"ai_provider"`
		}
		require.NoError(t, json.Unmarshal(do(user, http.MethodGet, "/api/latest/fleet/config", "", http.StatusOK), &resp))
		return resp.AIProvider
	}
	storedConfigJSON := func() string {
		var raw string
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(t.Context(), q, &raw, "SELECT json_value FROM app_config_json")
		})
		return raw
	}

	const key = "sk-ant-integration-key" //nolint:gosec // G101: test value, not a real credential
	body := `{"ai_provider":{"provider":"anthropic","api_key":"` + key + `","models":{"low":"claude-low","high":"claude-high"}}}`

	// Only global admins can change it.
	do("user1", http.MethodPatch, "/api/latest/fleet/config", body, http.StatusForbidden)
	do("user2", http.MethodPatch, "/api/latest/fleet/config", body, http.StatusForbidden)
	require.Empty(t, checkedKeys)

	resp := do("admin1", http.MethodPatch, "/api/latest/fleet/config", body, http.StatusOK)
	require.NotContains(t, string(resp), key)
	require.Equal(t, []string{key}, checkedKeys)
	require.NotContains(t, storedConfigJSON(), key)

	want := fleet.AIProviderSettings{
		Provider: fleet.AIProviderAnthropic,
		APIKey:   fleet.MaskedPassword,
		Models:   fleet.AIProviderModels{Low: "claude-low", High: "claude-high"},
	}
	for _, user := range []string{"admin1", "user1", "user2"} {
		require.Equal(t, want, getAIProvider(user), user)
	}

	// The stored key is decrypted for a check of a changed model.
	do("admin1", http.MethodPatch, "/api/latest/fleet/config", `{"ai_provider":{"models":{"high":"claude-higher"}}}`, http.StatusOK)
	require.Equal(t, []string{key, key}, checkedKeys)
	require.Equal(t, "claude-higher", getAIProvider("admin1").Models.High)

	// A failed check is a 422 on the contract's field.
	client.err = &llm.Error{Category: llm.CategoryInvalidKey}
	resp = do("admin1", http.MethodPatch, "/api/latest/fleet/config", `{"ai_provider":{"api_key":"sk-ant-bad"}}`, http.StatusUnprocessableEntity)
	require.Equal(t, map[string]string{"ai_provider.api_key": aiProviderReasonInvalidKey}, validationErrors(t, resp))
	client.err = nil

	// A stored key that can't be decrypted, after a private key change, is replaced by a new one.
	mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(t.Context(), "UPDATE mdm_config_assets SET value = RANDOM_BYTES(64) WHERE name = ? AND deleted_at IS NULL", fleet.MDMAssetAIProviderAPIKey)
		return err
	})
	resp = do("admin1", http.MethodPatch, "/api/latest/fleet/config", `{"ai_provider":{"models":{"high":"claude-high"}}}`, http.StatusUnprocessableEntity)
	require.Equal(t, map[string]string{"ai_provider.api_key": aiProviderReasonKeyRequired}, validationErrors(t, resp))
	const newKey = "sk-ant-integration-key-2" //nolint:gosec // G101: test value, not a real credential
	do("admin1", http.MethodPatch, "/api/latest/fleet/config", `{"ai_provider":{"api_key":"`+newKey+`"}}`, http.StatusOK)
	lastCheckedKey := func() string {
		if len(checkedKeys) == 0 {
			return ""
		}
		return checkedKeys[len(checkedKeys)-1]
	}
	require.Equal(t, newKey, lastCheckedKey())
	do("admin1", http.MethodPatch, "/api/latest/fleet/config", `{"ai_provider":{"models":{"high":"claude-high"}}}`, http.StatusOK)
	require.Equal(t, newKey, lastCheckedKey(), "the new key is stored and readable")

	// Clearing removes the key, so setting the provider again needs a new one.
	do("admin1", http.MethodPatch, "/api/latest/fleet/config", `{"ai_provider":{"provider":""}}`, http.StatusOK)
	require.Equal(t, fleet.AIProviderSettings{}, getAIProvider("admin1"))
	resp = do("admin1", http.MethodPatch, "/api/latest/fleet/config", `{"ai_provider":{"provider":"anthropic","models":{"low":"claude-low","high":"claude-high"}}}`, http.StatusUnprocessableEntity)
	require.Equal(t, map[string]string{"ai_provider.api_key": aiProviderReasonKeyRequired}, validationErrors(t, resp))

	var activitiesResp struct {
		Activities []struct {
			Type    string          `json:"type"`
			Details json.RawMessage `json:"details"`
		} `json:"activities"`
	}
	require.NoError(t, json.Unmarshal(do("admin1", http.MethodGet, "/api/latest/fleet/activities?order_key=id&order_direction=asc&per_page=100", "", http.StatusOK), &activitiesResp))
	var activities []string
	for _, a := range activitiesResp.Activities {
		if strings.HasSuffix(a.Type, "ai_provider") {
			var details bytes.Buffer
			require.NoError(t, json.Compact(&details, a.Details))
			activities = append(activities, a.Type+" "+details.String())
		}
	}
	require.Equal(t, []string{
		`changed_ai_provider {"provider":"anthropic"}`,
		`edited_custom_ai_provider {"provider":"anthropic"}`,
		`edited_custom_ai_provider {"provider":"anthropic"}`,
		`edited_custom_ai_provider {"provider":"anthropic"}`,
		`changed_ai_provider {"provider":"fleet"}`,
	}, activities)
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
