package llm

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const anthropicAnswer = `{
  "content": [
    {"type": "thinking", "thinking": "Let me think."},
    {"type": "text", "text": "` + "```json\\n{\\\"name\\\": \\\"Disable AirDrop\\\"}\\n```" + `"}
  ],
  "stop_reason": "end_turn",
  "usage": {"input_tokens": 20, "output_tokens": 10, "cache_read_input_tokens": 5000, "cache_creation_input_tokens": 0}
}`

func anthropicModel(capabilities string) fakeResponse {
	return fakeResponse{status: http.StatusOK, body: `{"id": "m", "type": "model", "lifecycle": "active", "capabilities": ` + capabilities + `}`}
}

const anthropicAllCapabilities = `{
  "effort": {"supported": true, "low": {"supported": true}, "medium": {"supported": true}, "high": {"supported": true}},
  "thinking": {"supported": true, "types": {"disabled": {"supported": true}, "between_tools": {"supported": true}}}
}`

func TestAnthropicPrompt(t *testing.T) {
	resetCaches(t)
	fake, srv := newFakeProvider(t, anthropicModel(anthropicAllCapabilities), fakeResponse{status: http.StatusOK, body: anthropicAnswer})
	client := newTestClient(ProviderAnthropic, srv.URL)

	resp, err := client.Prompt(t.Context(), Request{
		Model:              "claude-haiku-5-5",
		CachedSystemPrompt: "Stable instructions.",
		SystemPrompt:       "Per-request instructions.",
		Prompt:             testPrompt,
		Effort:             EffortLow,
		DisableThinking:    true,
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"name": "Disable AirDrop"}`, string(resp.JSON))
	assert.Equal(t, Usage{InputTokens: 20, OutputTokens: 10, CacheReadTokens: 5000}, resp.Usage)

	requests := fake.recorded()
	require.Len(t, requests, 2)
	lookup, message := requests[0], requests[1]
	assert.Equal(t, http.MethodGet, lookup.method)
	assert.Equal(t, "/v1/models/claude-haiku-5-5", lookup.path)
	assert.Equal(t, "/v1/messages", message.path)
	for _, req := range requests {
		assert.Equal(t, testAPIKey, req.header.Get("x-api-key"))
		assert.Equal(t, "2023-06-01", req.header.Get("anthropic-version"))
	}
	assert.Empty(t, message.header.Get("anthropic-beta"))
	assert.JSONEq(t, `{
		"model": "claude-haiku-5-5",
		"max_tokens": 8192,
		"system": [
			{"type": "text", "text": "Stable instructions.", "cache_control": {"type": "ephemeral", "ttl": "1h"}},
			{"type": "text", "text": "Per-request instructions."}
		],
		"messages": [{"role": "user", "content": `+jsonString(testPrompt+jsonPromptSuffix)+`}],
		"output_config": {"effort": "low"},
		"thinking": {"type": "disabled"}
	}`, toJSON(t, message.body))

	// The model's capabilities are looked up once.
	_, err = client.Prompt(t.Context(), Request{Model: "claude-haiku-5-5", Prompt: testPrompt})
	require.NoError(t, err)
	assert.Len(t, fake.recorded(), 3)
}

func TestAnthropicSystemPromptWithoutCaching(t *testing.T) {
	resetCaches(t)
	fake, srv := newFakeProvider(t, anthropicModel(anthropicAllCapabilities), fakeResponse{status: http.StatusOK, body: anthropicAnswer})
	_, err := newTestClient(ProviderAnthropic, srv.URL).Prompt(t.Context(), Request{Model: "m", SystemPrompt: "Only this.", Prompt: testPrompt})
	require.NoError(t, err)
	posts := fake.posts()
	require.Len(t, posts, 1)
	body := posts[0].body
	assert.Equal(t, "Only this.", body["system"])
	assert.NotContains(t, body, "output_config")
	assert.NotContains(t, body, "thinking")
}

// A model is only sent the settings it supports, so it answers without a failed request first.
func TestAnthropicSettingsFollowModelCapabilities(t *testing.T) {
	cases := []struct {
		name         string
		model        string
		capabilities string
		lookupFails  bool
		wantEffort   bool
		wantThinking string
		wantFallback bool
	}{
		{
			name:         "no effort, thinking off with between_tools",
			model:        "claude-sonnet-5-5",
			capabilities: `{"effort": {"supported": false}, "thinking": {"types": {"disabled": {"supported": false}, "between_tools": {"supported": true}}}}`,
			wantThinking: "between_tools",
			wantFallback: true,
		},
		{
			name:         "effort level not offered",
			model:        "m",
			capabilities: `{"effort": {"supported": true, "low": {"supported": false}}, "thinking": {"types": {"disabled": {"supported": true}}}}`,
			wantThinking: "disabled",
		},
		{
			name:         "nothing to turn off",
			model:        "m",
			capabilities: `{"effort": {"supported": true, "low": {"supported": true}}, "thinking": {"types": {}}}`,
			wantEffort:   true,
		},
		{name: "no capabilities: Haiku 4.5 rules", model: "claude-haiku-4-5-20251001", capabilities: `null`},
		{name: "no capabilities: Sonnet 5.5 rules", model: "claude-sonnet-5-5", capabilities: `null`, wantEffort: true, wantThinking: "between_tools", wantFallback: true},
		{name: "no capabilities: Opus 5.5 always thinks", model: "claude-opus-5-5", capabilities: `null`, wantEffort: true},
		{name: "no capabilities: Opus 5 can turn thinking off", model: "claude-opus-5", capabilities: `null`, wantEffort: true, wantThinking: "disabled"},
		// fleetdm.com only sends the fallback with the exact model ID.
		{name: "dated Sonnet 5.5 snapshot gets no fallback", model: "claude-sonnet-5-5-20261001", capabilities: `null`, wantEffort: true, wantThinking: "disabled"},
		{name: "lookup failed: rules", model: "claude-haiku-4-5", lookupFails: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetCaches(t)
			lookup := anthropicModel(tc.capabilities)
			if tc.lookupFails {
				lookup = fakeResponse{status: http.StatusServiceUnavailable, body: `{}`}
			}
			fake, srv := newFakeProvider(t, lookup, fakeResponse{status: http.StatusOK, body: anthropicAnswer})
			_, err := newTestClient(ProviderAnthropic, srv.URL).Prompt(t.Context(), Request{Model: tc.model, Prompt: testPrompt, Effort: EffortLow, DisableThinking: true})
			require.NoError(t, err)
			posts := fake.posts()
			require.Len(t, posts, 1)
			body := posts[0].body
			if tc.wantEffort {
				assert.Equal(t, map[string]any{"effort": "low"}, body["output_config"])
			} else {
				assert.NotContains(t, body, "output_config")
			}
			if tc.wantThinking != "" {
				assert.Equal(t, map[string]any{"type": tc.wantThinking}, body["thinking"])
			} else {
				assert.NotContains(t, body, "thinking")
			}
			if tc.wantFallback {
				assert.Equal(t, "default", body["fallbacks"])
				assert.Equal(t, anthropicServerSideFallbackBeta, posts[0].header.Get("anthropic-beta"))
			} else {
				assert.NotContains(t, body, "fallbacks")
				assert.Empty(t, posts[0].header.Get("anthropic-beta"))
			}
		})
	}
}

func TestAnthropicErrors(t *testing.T) {
	errorBody := func(errType, message, code string) string {
		return `{"type": "error", "error": {"type": "` + errType + `", "message": "` + message + `", "details": {"error_code": "` + code + `"}}, "request_id": "req_1"}`
	}
	cases := []struct {
		name     string
		status   int
		body     string
		category Category
	}{
		{"invalid key", 401, errorBody("authentication_error", "invalid x-api-key", ""), CategoryInvalidKey},
		{"no permission", 403, errorBody("permission_error", "Your API key does not have permission to use the specified resource.", ""), CategoryNoAccess},
		{"billing", 402, errorBody("billing_error", "There is an issue with your billing.", ""), CategoryNoCredits},
		{"credit balance", 400, errorBody("invalid_request_error", "Your credit balance is too low to access the Anthropic API. Please go to Plans & Billing to upgrade or purchase credits.", ""), CategoryNoCredits},
		{"spend limit set by the org", 400, errorBody("invalid_request_error", "You have reached your specified workspace API usage limits. Your spend limit resets on the 1st.", ""), CategoryNoCredits},
		{"monthly spend cap", 429, errorBody("rate_limit_error", "You have reached your API usage limits.", "enforced_spend_limit_reached"), CategoryNoCredits},
		{"rate limit", 429, errorBody("rate_limit_error", "Number of request tokens has exceeded your per-minute rate limit.", ""), CategoryRateLimited},
		{"model not found", 404, errorBody("not_found_error", "model: claude-nope", ""), CategoryModelNotFound},
		{"overloaded", 529, errorBody("overloaded_error", "Overloaded", ""), CategoryUnreachable},
		{"internal", 500, errorBody("api_error", "Internal server error", ""), CategoryUnreachable},
		{"timeout", 504, errorBody("timeout_error", "Request timed out", ""), CategoryUnreachable},
		{"other bad request", 400, errorBody("invalid_request_error", "messages: field required", ""), CategoryUnreadable},
		{"unparseable", 418, `teapot`, CategoryUnreadable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			llmErr := requireCategory(t, anthropicError(&apiResponse{statusCode: tc.status, body: []byte(tc.body)}), tc.category)
			assert.Equal(t, tc.status, llmErr.StatusCode)
			assert.False(t, llmErr.ModelAnswered)
		})
	}
}

func TestAnthropicAnswers(t *testing.T) {
	cases := []struct {
		name     string
		answer   string
		category Category
	}{
		{"refused", `{"content": [], "stop_reason": "refusal", "stop_details": {"category": "cyber"}}`, CategoryRefused},
		{"not JSON", `{"content": [{"type": "text", "text": "I can't help with that."}], "stop_reason": "end_turn"}`, CategoryUnreadable},
		{"no text block", `{"content": [{"type": "thinking", "thinking": "hm"}], "stop_reason": "max_tokens"}`, CategoryUnreadable},
		{"unparseable", `not json`, CategoryUnreadable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetCaches(t)
			_, srv := newFakeProvider(t, anthropicModel(anthropicAllCapabilities), fakeResponse{status: http.StatusOK, body: tc.answer})
			_, err := newTestClient(ProviderAnthropic, srv.URL).Prompt(t.Context(), Request{Model: "m", Prompt: testPrompt})
			llmErr := requireCategory(t, err, tc.category)
			assert.True(t, llmErr.ModelAnswered)
		})
	}

	// A model that isn't found, or a key that's wrong, fails at the lookup without a generation.
	resetCaches(t)
	for status, category := range map[int]Category{404: CategoryModelNotFound, 401: CategoryInvalidKey, 403: CategoryNoAccess} {
		fake, srv := newFakeProvider(t, fakeResponse{status: status, body: `{}`})
		_, err := newTestClient(ProviderAnthropic, srv.URL).Prompt(t.Context(), Request{Model: "m", Prompt: testPrompt})
		requireCategory(t, err, category)
		assert.Empty(t, fake.posts())
	}

	// A retired model is listed, but can't be used.
	fake, srv := newFakeProvider(t, fakeResponse{status: http.StatusOK, body: `{"id": "m", "lifecycle": "retired"}`})
	_, err := newTestClient(ProviderAnthropic, srv.URL).Prompt(t.Context(), Request{Model: "m", Prompt: testPrompt})
	requireCategory(t, err, CategoryModelNotFound)
	assert.Empty(t, fake.posts())
}

func TestAnthropicCheckSettings(t *testing.T) {
	resetCaches(t)
	srv := http.NewServeMux()
	srv.HandleFunc("GET /v1/models/claude-haiku-5-5", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id": "claude-haiku-5-5", "lifecycle": "active"}`))
	})
	srv.HandleFunc("GET /v1/models/claude-odd", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`not json`))
	})
	srv.HandleFunc("GET /v1/models/claude-retired", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id": "claude-retired", "lifecycle": "retired"}`))
	})
	srv.HandleFunc("GET /v1/models/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"type": "error", "error": {"type": "not_found_error", "message": "model not found"}}`))
	})
	var posts int
	srv.HandleFunc("POST /", func(w http.ResponseWriter, r *http.Request) { posts++ })
	server := newServer(t, srv)

	// A record that can't be read still means the model exists, and the other models are still checked.
	problems, err := newTestClient(ProviderAnthropic, server.URL).CheckSettings(t.Context(), "claude-odd", "claude-haiku-5-5", "claude-nope", "claude-retired", "has space", "claude-haiku-5-5")
	require.NoError(t, err)
	assert.Equal(t, map[string]Category{
		"claude-nope":    CategoryModelNotFound,
		"claude-retired": CategoryModelNotFound,
		"has space":      CategoryModelNotFound,
	}, problems)
	assert.Zero(t, posts, "the check spends no tokens")

	for status, category := range map[int]Category{401: CategoryInvalidKey, 403: CategoryNoAccess, 429: CategoryRateLimited, 529: CategoryUnreachable} {
		_, failing := newFakeProvider(t, fakeResponse{status: status, body: `{}`})
		_, err := newTestClient(ProviderAnthropic, failing.URL).CheckSettings(t.Context(), "claude-haiku-5-5")
		requireCategory(t, err, category)
	}

	// With no usable model ID, the key is still checked.
	fake, keyCheck := newFakeProvider(t, fakeResponse{status: http.StatusUnauthorized, body: `{}`})
	_, err = newTestClient(ProviderAnthropic, keyCheck.URL).CheckSettings(t.Context(), "has space")
	requireCategory(t, err, CategoryInvalidKey)
	require.Len(t, fake.recorded(), 1)
	assert.Equal(t, "/v1/models", fake.recorded()[0].path)
}

func toJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestAnthropicRecordedResponses(t *testing.T) {
	for _, tc := range []struct {
		fixture  string
		category Category
	}{
		{"401-invalid-key", CategoryInvalidKey},
		{"404-model-lookup-not-found", CategoryModelNotFound},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			resetCaches(t)
			fake, srv := newFakeProvider(t, recordedFrom(t, "anthropic", tc.fixture))
			_, err := newTestClient(ProviderAnthropic, srv.URL).Prompt(t.Context(), Request{Model: "claude-haiku-5-5", Prompt: testPrompt})
			requireCategory(t, err, tc.category)
			assert.Empty(t, fake.posts(), "the lookup stops it before a generation")
		})
	}
	for _, tc := range []struct {
		fixture  string
		category Category
	}{
		{"401-invalid-key-at-generation", CategoryInvalidKey},
		{"404-model-not-found-at-generation", CategoryModelNotFound},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			resetCaches(t)
			_, srv := newFakeProvider(t, recordedFrom(t, "anthropic", "200-model-lookup-haiku-5-5"), recordedFrom(t, "anthropic", tc.fixture))
			_, err := newTestClient(ProviderAnthropic, srv.URL).Prompt(t.Context(), Request{Model: "claude-haiku-5-5", Prompt: testPrompt})
			requireCategory(t, err, tc.category)
		})
	}

	// The capabilities each model reports give the same settings fleetdm.com sends by model name.
	for _, tc := range []struct {
		model        string
		wantEffort   bool
		wantThinking string
	}{
		{"haiku-5-5", true, "disabled"},
		{"sonnet-5-5", true, "between_tools"},
		{"haiku-4-5", false, "disabled"},
	} {
		t.Run(tc.model, func(t *testing.T) {
			resetCaches(t)
			fake, srv := newFakeProvider(t, recordedFrom(t, "anthropic", "200-model-lookup-"+tc.model), recordedFrom(t, "anthropic", "200-answer"))
			resp, err := newTestClient(ProviderAnthropic, srv.URL).Prompt(t.Context(), Request{Model: "claude-" + tc.model, Prompt: testPrompt, Effort: EffortLow, DisableThinking: true})
			require.NoError(t, err)
			assert.JSONEq(t, `{"ok": true}`, string(resp.JSON))
			posts := fake.posts()
			require.Len(t, posts, 1)
			if tc.wantEffort {
				assert.Equal(t, map[string]any{"effort": "low"}, posts[0].body["output_config"])
			} else {
				assert.NotContains(t, posts[0].body, "output_config")
			}
			assert.Equal(t, map[string]any{"type": tc.wantThinking}, posts[0].body["thinking"])
		})
	}
}
