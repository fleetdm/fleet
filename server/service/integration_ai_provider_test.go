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
