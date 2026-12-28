package llm

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const openAIAnswer = `{
  "status": "completed",
  "output": [
    {"type": "reasoning", "summary": []},
    {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "{\"name\": \"Disable AirDrop\"}"}]}
  ],
  "usage": {"input_tokens": 2048, "output_tokens": 12, "input_tokens_details": {"cached_tokens": 1920, "cache_write_tokens": 128}}
}`

func newServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func TestOpenAIPrompt(t *testing.T) {
	resetCaches(t)
	fake, srv := newFakeProvider(t, fakeResponse{status: http.StatusOK, body: openAIAnswer})
	resp, err := newTestClient(ProviderOpenAI, srv.URL).Prompt(t.Context(), Request{
		Model:              "gpt-6-mini",
		CachedSystemPrompt: "Stable instructions.",
		SystemPrompt:       "Per-request instructions.",
		Prompt:             testPrompt,
		Effort:             EffortLow,
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"name": "Disable AirDrop"}`, string(resp.JSON))
	assert.Equal(t, Usage{InputTokens: 2048, OutputTokens: 12, CacheReadTokens: 1920, CacheWriteTokens: 128}, resp.Usage)

	posts := fake.posts()
	require.Len(t, posts, 1)
	assert.Equal(t, "/v1/responses", posts[0].path)
	assert.Equal(t, "Bearer "+testAPIKey, posts[0].header.Get("Authorization"))
	// The stable part ends in an explicit cache breakpoint, which top-level instructions can't hold.
	assert.JSONEq(t, `{
		"model": "gpt-6-mini",
		"input": [
			{"type": "message", "role": "developer", "content": [
				{"type": "input_text", "text": "Stable instructions.", "prompt_cache_breakpoint": {"mode": "explicit"}},
				{"type": "input_text", "text": "Per-request instructions."}
			]},
			{"type": "message", "role": "user", "content": [{"type": "input_text", "text": `+jsonString(testPrompt+jsonPromptSuffix)+`}]}
		],
		"max_output_tokens": 8192,
		"prompt_cache_key": "fleet-7ddecd0cd360558157060fcc1b96bbe4",
		"prompt_cache_options": {"mode": "explicit"},
		"store": false,
		"reasoning": {"effort": "low"},
		"service_tier": "fast"
	}`, toJSON(t, posts[0].body))

	// The cache key depends only on the cached part, so requests that share it share a cache.
	_, err = newTestClient(ProviderOpenAI, srv.URL).Prompt(t.Context(), Request{Model: "gpt-6-mini", CachedSystemPrompt: "Stable instructions.", SystemPrompt: "Other.", Prompt: "Other."})
	require.NoError(t, err)
	posts = fake.posts()
	require.Len(t, posts, 2)
	assert.Equal(t, posts[0].body["prompt_cache_key"], posts[1].body["prompt_cache_key"])

	// A system prompt with nothing to cache is sent as instructions, without caching settings.
	_, err = newTestClient(ProviderOpenAI, srv.URL).Prompt(t.Context(), Request{Model: "gpt-6-mini", SystemPrompt: "Per-request instructions.", Prompt: testPrompt})
	require.NoError(t, err)
	posts = fake.posts()
	require.Len(t, posts, 3)
	assert.Equal(t, "Per-request instructions.", posts[2].body["instructions"])
	assert.Equal(t, testPrompt+jsonPromptSuffix, posts[2].body["input"])
	assert.NotContains(t, posts[2].body, "prompt_cache_options")
	assert.NotContains(t, posts[2].body, "prompt_cache_key")
}

// A model before GPT-5.6 that rejects explicit cache breakpoints still answers, with the stable part sent first as
// instructions, and later requests don't send breakpoints again.  OpenAI doesn't document this rejection, so it's
// written in the shape of its other unsupported-parameter errors.
func TestOpenAIUnsupportedExplicitCache(t *testing.T) {
	answered := recorded(t, "200-answer")
	for name, rejection := range map[string]string{
		"named parameter":   `{"error": {"message": "Unsupported parameter: 'prompt_cache_options' is not supported with this model.", "type": "invalid_request_error", "param": "prompt_cache_options", "code": "unsupported_parameter"}}`,
		"breakpoint":        `{"error": {"message": "Unknown parameter: 'input[0].content[0].prompt_cache_breakpoint'.", "type": "invalid_request_error", "param": "input[0].content[0].prompt_cache_breakpoint", "code": "unknown_parameter"}}`,
		"only in a message": `{"error": {"message": "Explicit prompt_cache breakpoints are not supported with this model.", "type": "invalid_request_error", "param": null, "code": null}}`,
	} {
		t.Run(name, func(t *testing.T) {
			resetCaches(t)
			fake, srv := newFakeProvider(t, fakeResponse{status: http.StatusBadRequest, body: rejection}, answered)
			client := newTestClient(ProviderOpenAI, srv.URL)
			req := Request{Model: "gpt-5", CachedSystemPrompt: "Stable instructions.", SystemPrompt: "Per-request instructions.", Prompt: testPrompt}
			_, err := client.Prompt(t.Context(), req)
			require.NoError(t, err)
			posts := fake.posts()
			require.Len(t, posts, 2)
			assert.Contains(t, posts[0].body, "prompt_cache_options")
			assert.NotContains(t, posts[1].body, "prompt_cache_options")
			assert.Equal(t, "Stable instructions.\n\nPer-request instructions.", posts[1].body["instructions"])
			assert.Equal(t, testPrompt+jsonPromptSuffix, posts[1].body["input"])
			assert.Equal(t, posts[0].body["prompt_cache_key"], posts[1].body["prompt_cache_key"])

			_, err = client.Prompt(t.Context(), req)
			require.NoError(t, err)
			posts = fake.posts()
			require.Len(t, posts, 3, "breakpoints aren't sent again")
			assert.NotContains(t, posts[2].body, "prompt_cache_options")
		})
	}

	t.Run("a rejection without breakpoints sent is an error", func(t *testing.T) {
		resetCaches(t)
		rejection := `{"error": {"message": "Unsupported parameter: 'prompt_cache_options'.", "type": "invalid_request_error", "param": "prompt_cache_options", "code": "unsupported_parameter"}}`
		fake, srv := newFakeProvider(t, fakeResponse{status: http.StatusBadRequest, body: rejection})
		_, err := newTestClient(ProviderOpenAI, srv.URL).Prompt(t.Context(), Request{Model: "gpt-5", Prompt: testPrompt})
		requireCategory(t, err, CategoryUnreadable)
		assert.Len(t, fake.posts(), 1)
	})

	t.Run("a model that rejects both learns both", func(t *testing.T) {
		resetCaches(t)
		rejection := fakeResponse{status: http.StatusBadRequest, body: `{"error": {"message": "x", "type": "invalid_request_error", "param": "prompt_cache_options", "code": "unsupported_parameter"}}`}
		fake, srv := newFakeProvider(t, rejection, recorded(t, "400-reasoning-unsupported-parameter"), recorded(t, "200-answer-non-reasoning-model"))
		_, err := newTestClient(ProviderOpenAI, srv.URL).Prompt(t.Context(), Request{Model: "gpt-4.1-mini", CachedSystemPrompt: "Stable instructions.", Prompt: testPrompt, Effort: EffortLow})
		require.NoError(t, err)
		posts := fake.posts()
		require.Len(t, posts, 3)
		assert.NotContains(t, posts[2].body, "prompt_cache_options")
		assert.NotContains(t, posts[2].body, "reasoning")
	})
}

func TestOpenAIStoreIsAlwaysSent(t *testing.T) {
	resetCaches(t)
	fake, srv := newFakeProvider(t, fakeResponse{status: http.StatusOK, body: openAIAnswer})
	_, err := newTestClient(ProviderOpenAI, srv.URL).Prompt(t.Context(), Request{Model: "gpt-6", Prompt: testPrompt})
	require.NoError(t, err)
	posts := fake.posts()
	require.Len(t, posts, 1)
	body := posts[0].body
	assert.Equal(t, false, body["store"])
	assert.NotContains(t, body, "reasoning")
	assert.NotContains(t, body, "instructions")
	assert.NotContains(t, body, "prompt_cache_key")
}

func TestOpenAIServiceTier(t *testing.T) {
	resetCaches(t)
	answer := fakeResponse{status: http.StatusOK, body: `{
		"status": "completed",
		"service_tier": "default",
		"output": [{"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "{}"}]}]
	}`}
	fake, srv := newFakeProvider(t, answer, answer)
	client := newTestClient(ProviderOpenAI, srv.URL)
	resp, err := client.Prompt(t.Context(), Request{Model: "gpt-6", Prompt: testPrompt})
	require.NoError(t, err)
	_, err = client.Prompt(t.Context(), Request{Model: "gpt-6", Prompt: testPrompt, ServiceTier: "default"})
	require.NoError(t, err)
	posts := fake.posts()
	require.Len(t, posts, 2)
	assert.Equal(t, DefaultOpenAIServiceTier, posts[0].body["service_tier"])
	assert.Equal(t, "default", posts[1].body["service_tier"])
	// OpenAI can serve a request at a tier other than the one asked for, and says so.
	assert.Equal(t, "default", resp.ServiceTier)
}

func TestOpenAIUnsupportedServiceTier(t *testing.T) {
	for name, rejection := range map[string]string{
		"named parameter":   `{"error": {"message": "Unsupported value: 'service_tier' does not support 'fast' with this model.", "type": "invalid_request_error", "param": "service_tier", "code": "unsupported_value"}}`,
		"only in a message": `{"error": {"message": "The requested service_tier is not available for this model.", "type": "invalid_request_error", "param": null, "code": null}}`,
	} {
		t.Run(name, func(t *testing.T) {
			resetCaches(t)
			fake, srv := newFakeProvider(t, fakeResponse{status: http.StatusBadRequest, body: rejection}, recorded(t, "200-answer"), recorded(t, "200-answer"))
			client := newTestClient(ProviderOpenAI, srv.URL)
			_, err := client.Prompt(t.Context(), Request{Model: "gpt-5", Prompt: testPrompt})
			require.NoError(t, err)
			posts := fake.posts()
			require.Len(t, posts, 2)
			assert.Equal(t, DefaultOpenAIServiceTier, posts[0].body["service_tier"])
			assert.NotContains(t, posts[1].body, "service_tier")

			_, err = client.Prompt(t.Context(), Request{Model: "gpt-5", Prompt: testPrompt})
			require.NoError(t, err)
			posts = fake.posts()
			require.Len(t, posts, 3, "the tier isn't sent again")
			assert.NotContains(t, posts[2].body, "service_tier")
		})
	}
}

// A model that rejects a reasoning setting still answers, and later requests don't send that setting again.
// recorded is a response recorded from OpenAI (see testdata/README.md), named for its HTTP status.
func recorded(t *testing.T, name string) fakeResponse {
	t.Helper()
	return recordedFrom(t, "openai", name)
}

func recordedFrom(t *testing.T, provider, name string) fakeResponse {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", provider, name+".json"))
	require.NoError(t, err)
	status, err := strconv.Atoi(name[:3])
	require.NoError(t, err)
	return fakeResponse{status: status, body: string(body)}
}

// A model that rejects a reasoning setting still answers, and later requests don't send that setting again.
func TestOpenAIUnsupportedReasoning(t *testing.T) {
	answered := recorded(t, "200-answer")

	t.Run("thinking off falls back to minimal on a model without none", func(t *testing.T) {
		resetCaches(t)
		fake, srv := newFakeProvider(t, recorded(t, "400-reasoning-none-unsupported-value"), answered)
		client := newTestClient(ProviderOpenAI, srv.URL)
		_, err := client.Prompt(t.Context(), Request{Model: "gpt-5-nano", Prompt: testPrompt, Effort: EffortLow, DisableThinking: true})
		require.NoError(t, err)
		posts := fake.posts()
		require.Len(t, posts, 2)
		assert.Equal(t, map[string]any{"effort": "none"}, posts[0].body["reasoning"])
		assert.Equal(t, map[string]any{"effort": "minimal"}, posts[1].body["reasoning"])

		_, err = client.Prompt(t.Context(), Request{Model: "gpt-5-nano", Prompt: testPrompt, Effort: EffortLow, DisableThinking: true})
		require.NoError(t, err)
		posts = fake.posts()
		require.Len(t, posts, 3, "the rejected setting isn't sent again")
		assert.Equal(t, map[string]any{"effort": "minimal"}, posts[2].body["reasoning"])
	})

	t.Run("thinking off falls back to the requested effort when minimal is rejected too", func(t *testing.T) {
		resetCaches(t)
		rejectedValue := recorded(t, "400-reasoning-none-unsupported-value")
		fake, srv := newFakeProvider(t, rejectedValue, rejectedValue, answered)
		_, err := newTestClient(ProviderOpenAI, srv.URL).Prompt(t.Context(), Request{Model: "gpt-6", Prompt: testPrompt, Effort: EffortLow, DisableThinking: true})
		require.NoError(t, err)
		posts := fake.posts()
		require.Len(t, posts, 3)
		assert.Equal(t, map[string]any{"effort": "low"}, posts[2].body["reasoning"])
	})

	t.Run("a model without reasoning answers without it after one rejection", func(t *testing.T) {
		resetCaches(t)
		fake, srv := newFakeProvider(t, recorded(t, "400-reasoning-unsupported-parameter"), recorded(t, "200-answer-non-reasoning-model"))
		client := newTestClient(ProviderOpenAI, srv.URL)
		_, err := client.Prompt(t.Context(), Request{Model: "gpt-4.1-mini", Prompt: testPrompt, Effort: EffortLow, DisableThinking: true})
		require.NoError(t, err)
		posts := fake.posts()
		require.Len(t, posts, 2)
		assert.NotContains(t, posts[1].body, "reasoning")

		_, err = client.Prompt(t.Context(), Request{Model: "gpt-4.1-mini", Prompt: testPrompt, Effort: EffortHigh})
		require.NoError(t, err)
		posts = fake.posts()
		require.Len(t, posts, 3)
		assert.NotContains(t, posts[2].body, "reasoning")
	})

	t.Run("a rejection without reasoning sent is an error", func(t *testing.T) {
		resetCaches(t)
		fake, srv := newFakeProvider(t, recorded(t, "400-reasoning-unsupported-parameter"))
		_, err := newTestClient(ProviderOpenAI, srv.URL).Prompt(t.Context(), Request{Model: "gpt-4.1-mini", Prompt: testPrompt, Effort: EffortLow})
		requireCategory(t, err, CategoryUnreadable)
		assert.Len(t, fake.posts(), 2)
	})
}

func TestOpenAIRecordedResponses(t *testing.T) {
	for _, tc := range []struct {
		fixture  string
		category Category
	}{
		{"401-invalid-key", CategoryInvalidKey},
		{"401-invalid-key-at-generation", CategoryInvalidKey},
		{"404-model-lookup-not-found", CategoryModelNotFound},
		{"404-model-not-found-at-generation", CategoryModelNotFound},
		// A non-text model the name list misses fails at generation as not found.
		{"404-embedding-model-at-generation", CategoryModelNotFound},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			resetCaches(t)
			_, srv := newFakeProvider(t, recorded(t, tc.fixture))
			_, err := newTestClient(ProviderOpenAI, srv.URL).Prompt(t.Context(), Request{Model: "gpt-5.4-nano", Prompt: testPrompt})
			requireCategory(t, err, tc.category)
		})
	}

	for _, fixture := range []string{"200-answer", "200-answer-non-reasoning-model"} {
		resetCaches(t)
		_, srv := newFakeProvider(t, recorded(t, fixture))
		resp, err := newTestClient(ProviderOpenAI, srv.URL).Prompt(t.Context(), Request{Model: "gpt-5.4-nano", Prompt: testPrompt})
		require.NoError(t, err, fixture)
		assert.JSONEq(t, `{"ok": true}`, string(resp.JSON), fixture)
		assert.Positive(t, resp.Usage.InputTokens, fixture)
		assert.Equal(t, "default", resp.ServiceTier, fixture)
	}

	mux := http.NewServeMux()
	lookup, notFound := recorded(t, "200-model-lookup"), recorded(t, "404-model-lookup-not-found")
	mux.HandleFunc("GET /v1/models/gpt-5.4-nano", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(lookup.body)) })
	mux.HandleFunc("GET /v1/models/gpt-nope-60244", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(notFound.status)
		_, _ = w.Write([]byte(notFound.body))
	})
	problems, err := newTestClient(ProviderOpenAI, newServer(t, mux).URL).CheckSettings(t.Context(), "gpt-5.4-nano", "gpt-nope-60244")
	require.NoError(t, err)
	assert.Equal(t, map[string]Category{"gpt-nope-60244": CategoryModelNotFound}, problems)
}

func TestOpenAIErrors(t *testing.T) {
	errorBody := func(errType, message, param, code string) string {
		return `{"error": {"message": "` + message + `", "type": "` + errType + `", "param": ` + nullable(param) + `, "code": ` + nullable(code) + `}}`
	}
	cases := []struct {
		name     string
		status   int
		body     string
		category Category
	}{
		{"invalid key", 401, errorBody("invalid_request_error", "Incorrect API key provided: sk-abc***xyz.", "", "invalid_api_key"), CategoryInvalidKey},
		{"missing scopes", 401, errorBody("invalid_request_error", "You have insufficient permissions for this operation. Missing scopes: api.model.read.", "", ""), CategoryNoAccess},
		{"model not allowed", 403, errorBody("invalid_request_error", "The model is not allowed for this key.", "", "model_not_allowed"), CategoryNoAccess},
		{"region", 403, errorBody("request_forbidden", "Country, region, or territory not supported", "", "unsupported_country_region_territory"), CategoryNoAccess},
		{"model not found", 404, errorBody("invalid_request_error", "The model `gpt-nope` does not exist or you do not have access to it.", "", "model_not_found"), CategoryModelNotFound},
		{"model can't serve this request", 400, errorBody("invalid_request_error", "This model is not supported in the Responses API.", "model", ""), CategoryModelNotFound},
		{"no quota", 429, errorBody("insufficient_quota", "You exceeded your current quota.", "", "insufficient_quota"), CategoryNoCredits},
		{"credits exhausted", 429, errorBody("insufficient_quota", "No prepaid credits remaining.", "", "credit_balance_exhausted"), CategoryNoCredits},
		{"project spend limit", 429, errorBody("insufficient_quota", "Your project reached its enforced spend limit.", "", "project_spend_limit_exceeded"), CategoryNoCredits},
		{"key spend limit", 429, errorBody("insufficient_quota", "Your project API key reached its monthly hard spend limit.", "", "api_key_spend_limit_exceeded"), CategoryNoCredits},
		{"usage limit", 429, errorBody("insufficient_quota", "Your organization reached its OpenAI-assigned usage limit.", "", "organization_usage_limit_exceeded"), CategoryNoCredits},
		{"rate limit", 429, errorBody("requests", "Rate limit reached for requests.", "", "rate_limit_exceeded"), CategoryRateLimited},
		{"slow down", 429, errorBody("rate_limit_error", "Your request rate increased too quickly.", "", "slow_down"), CategoryRateLimited},
		{"overloaded", 503, errorBody("service_unavailable_error", "The requested model is temporarily overloaded.", "", "server_is_overloaded"), CategoryUnreachable},
		{"server error", 500, errorBody("server_error", "The server had an error while processing your request.", "", ""), CategoryUnreachable},
		{"other bad request", 400, errorBody("invalid_request_error", "Missing required parameter: 'input'.", "input", "missing_required_parameter"), CategoryUnreadable},
		{"unparseable", 418, `teapot`, CategoryUnreadable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			llmErr := requireCategory(t, openAIError(&apiResponse{statusCode: tc.status, body: []byte(tc.body)}), tc.category)
			assert.Equal(t, tc.status, llmErr.StatusCode)
		})
	}
}

func nullable(s string) string {
	if s == "" {
		return "null"
	}
	return `"` + s + `"`
}

func TestOpenAIAnswers(t *testing.T) {
	cases := []struct {
		name     string
		answer   string
		category Category
	}{
		{"refused", `{"status": "completed", "output": [{"type": "message", "content": [{"type": "refusal", "refusal": "I can't help with that."}]}]}`, CategoryRefused},
		{"content filter", `{"status": "incomplete", "incomplete_details": {"reason": "content_filter"}, "output": []}`, CategoryRefused},
		{"cut off", `{"status": "incomplete", "incomplete_details": {"reason": "max_output_tokens"}, "output": [{"type": "message", "content": [{"type": "output_text", "text": "{\"name\": \"Dis"}]}]}`, CategoryUnreadable},
		{"not JSON", `{"status": "completed", "output": [{"type": "message", "content": [{"type": "output_text", "text": "Sure!"}]}]}`, CategoryUnreadable},
		{"no message", `{"status": "completed", "output": [{"type": "reasoning"}]}`, CategoryUnreadable},
		{"only commentary", `{"status": "completed", "output": [{"type": "message", "phase": "commentary", "content": [{"type": "output_text", "text": "{\"step\": 1}"}]}]}`, CategoryUnreadable},
		{"second message ignored", `{"status": "completed", "output": [{"type": "message", "content": [{"type": "output_text", "text": "Sure"}]}, {"type": "message", "content": [{"type": "output_text", "text": "{\"a\": 1}"}]}]}`, CategoryUnreadable},
		{"unparseable", `not json`, CategoryUnreadable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetCaches(t)
			_, srv := newFakeProvider(t, fakeResponse{status: http.StatusOK, body: tc.answer})
			_, err := newTestClient(ProviderOpenAI, srv.URL).Prompt(t.Context(), Request{Model: "gpt-6", Prompt: testPrompt})
			llmErr := requireCategory(t, err, tc.category)
			assert.True(t, llmErr.ModelAnswered)
		})
	}
	// Models that mark phases send the answer as "final_answer", which can follow interim commentary.
	for name, output := range map[string]string{
		"after commentary":  `[{"type": "message", "phase": "commentary", "content": [{"type": "output_text", "text": "{\"step\": 1}"}]}, {"type": "message", "phase": "final_answer", "content": [{"type": "output_text", "text": "{\"a\": 1}"}]}]`,
		"before commentary": `[{"type": "message", "phase": "final_answer", "content": [{"type": "output_text", "text": "{\"a\": 1}"}]}, {"type": "message", "phase": "commentary", "content": [{"type": "output_text", "text": "{\"step\": 2}"}]}]`,
	} {
		resetCaches(t)
		_, srv := newFakeProvider(t, fakeResponse{status: http.StatusOK, body: `{"status": "completed", "output": ` + output + `}`})
		resp, err := newTestClient(ProviderOpenAI, srv.URL).Prompt(t.Context(), Request{Model: "gpt-6", Prompt: testPrompt})
		require.NoError(t, err, name)
		assert.JSONEq(t, `{"a": 1}`, string(resp.JSON), name)
	}

	// The first message's text can come in parts.
	_, srv := newFakeProvider(t, fakeResponse{status: http.StatusOK, body: `{"status": "completed", "output": [{"type": "message", "content": [{"type": "output_text", "text": "{\"a\":"}, {"type": "output_text", "text": " 1}"}]}]}`})
	resp, err := newTestClient(ProviderOpenAI, srv.URL).Prompt(t.Context(), Request{Model: "gpt-6", Prompt: testPrompt})
	require.NoError(t, err)
	assert.JSONEq(t, `{"a": 1}`, string(resp.JSON))
}

func TestOpenAICheckSettings(t *testing.T) {
	mux := http.NewServeMux()
	var posts int
	mux.HandleFunc("POST /", func(w http.ResponseWriter, r *http.Request) { posts++ })
	mux.HandleFunc("GET /v1/models/{model}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("model") == "gpt-nope" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error": {"message": "The model does not exist.", "type": "invalid_request_error", "param": "model", "code": "model_not_found"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id": "` + r.PathValue("model") + `", "object": "model", "owned_by": "openai"}`)) //nolint:gosec // a test server echoing the model ID
	})
	srv := newServer(t, mux)

	problems, err := newTestClient(ProviderOpenAI, srv.URL).CheckSettings(t.Context(),
		"gpt-6-mini", "gpt-nope", "text-embedding-3-small", "whisper-1", "gpt-4o-mini-tts", "gpt-realtime", "ft:gpt-6:my-org::abc123")
	require.NoError(t, err)
	assert.Equal(t, map[string]Category{
		"gpt-nope":               CategoryModelNotFound,
		"text-embedding-3-small": CategoryNotTextModel,
		"whisper-1":              CategoryNotTextModel,
		"gpt-4o-mini-tts":        CategoryNotTextModel,
		"gpt-realtime":           CategoryNotTextModel,
	}, problems)
	assert.Zero(t, posts, "the check spends no tokens")

	for _, tc := range []struct {
		status   int
		body     string
		category Category
	}{
		{401, `{"error": {"message": "Incorrect API key provided.", "code": "invalid_api_key"}}`, CategoryInvalidKey},
		{401, `{"error": {"message": "You have insufficient permissions for this operation. Missing scopes: api.model.read."}}`, CategoryNoAccess},
		{429, `{"error": {"message": "Rate limit reached.", "code": "rate_limit_exceeded"}}`, CategoryRateLimited},
		{503, `{}`, CategoryUnreachable},
	} {
		_, failing := newFakeProvider(t, fakeResponse{status: tc.status, body: tc.body})
		_, err := newTestClient(ProviderOpenAI, failing.URL).CheckSettings(t.Context(), "gpt-6-mini")
		requireCategory(t, err, tc.category)
	}
}

func TestOpenAINonTextModels(t *testing.T) {
	for _, model := range []string{
		"text-embedding-3-small", "text-embedding-3-large", "tts-1", "tts-1-hd", "whisper-1", "dall-e-3", "gpt-image-1",
		"sora-2", "omni-moderation-latest", "gpt-4o-transcribe", "gpt-4o-mini-transcribe", "gpt-4o-mini-tts",
		"gpt-realtime", "gpt-4o-realtime-preview", "gpt-audio", "gpt-live-1", "gpt-live-transcribe", "gpt-transcribe",
		"gpt-realtime-whisper", "text-embedding-ada-002", "gpt-image-2.5-flare",
	} {
		assert.True(t, isOpenAINonTextModel(model), model)
	}
	for _, model := range []string{"gpt-6", "gpt-6-mini", "gpt-6-chat", "gpt-6.2-sol", "gpt-5.4-nano", "gpt-4.1-mini", "o3", "chat-latest", "ft:gpt-6:my-org::abc123", "ft:gpt-4o-mini:org:custom:id"} {
		assert.False(t, isOpenAINonTextModel(model), model)
	}
}

// A slower request that learned less must not erase what a faster one learned about the same model.
func TestOpenAIModelLimitsMerge(t *testing.T) {
	resetCaches(t)
	rememberModelLimits("gpt-6", openAIModelLimits{noNone: true})
	rememberModelLimits("gpt-6", openAIModelLimits{noMinimal: true})
	rememberModelLimits("gpt-6", openAIModelLimits{noNone: true})
	cached, ok := openAIModelSupport.Load("gpt-6")
	require.True(t, ok)
	assert.Equal(t, openAIModelLimits{noNone: true, noMinimal: true}, cached)

	resetCaches(t)
	var wg sync.WaitGroup
	for i := range 50 {
		learned := []openAIModelLimits{{noNone: true}, {noMinimal: true}, {noReasoning: true}}[i%3]
		wg.Go(func() { rememberModelLimits("gpt-6", learned) })
	}
	wg.Wait()
	cached, ok = openAIModelSupport.Load("gpt-6")
	require.True(t, ok)
	assert.Equal(t, openAIModelLimits{noNone: true, noMinimal: true, noReasoning: true}, cached)
	rememberModelLimits("gpt-6", openAIModelLimits{noExplicitCache: true})
	cached, ok = openAIModelSupport.Load("gpt-6")
	require.True(t, ok)
	assert.Equal(t, openAIModelLimits{noNone: true, noMinimal: true, noReasoning: true, noExplicitCache: true}, cached)
}
