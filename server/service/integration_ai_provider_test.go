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
