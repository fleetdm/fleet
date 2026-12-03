package llm

import (
	"net/http"
	"net/http/httptest"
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
  "usage": {"input_tokens": 2048, "output_tokens": 12, "input_tokens_details": {"cached_tokens": 1920}}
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
	assert.Equal(t, Usage{InputTokens: 2048, OutputTokens: 12, CacheReadTokens: 1920}, resp.Usage)

	posts := fake.posts()
	require.Len(t, posts, 1)
	assert.Equal(t, "/v1/responses", posts[0].path)
	assert.Equal(t, "Bearer "+testAPIKey, posts[0].header.Get("Authorization"))
	assert.JSONEq(t, `{
		"model": "gpt-6-mini",
		"instructions": "Stable instructions.\n\nPer-request instructions.",
		"input": `+jsonString(testPrompt+jsonPromptSuffix)+`,
		"max_output_tokens": 8192,
		"store": false,
		"reasoning": {"effort": "low"}
	}`, toJSON(t, posts[0].body))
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
}

// A model that rejects a reasoning setting still answers, and later requests don't send that setting again.
func TestOpenAIUnsupportedReasoning(t *testing.T) {
	rejected := fakeResponse{status: http.StatusBadRequest, body: `{"error": {"message": "Unsupported value: 'reasoning.effort' does not support 'none' with this model.", "type": "invalid_request_error", "param": "reasoning.effort", "code": "unsupported_value"}}`}
	unsupported := fakeResponse{status: http.StatusBadRequest, body: `{"error": {"message": "Unsupported parameter: 'reasoning.effort' is not supported with this model.", "type": "invalid_request_error", "param": "reasoning.effort", "code": "unsupported_parameter"}}`}
	answered := fakeResponse{status: http.StatusOK, body: openAIAnswer}

	t.Run("thinking off falls back to the requested effort", func(t *testing.T) {
		resetCaches(t)
		fake, srv := newFakeProvider(t, rejected, answered)
		client := newTestClient(ProviderOpenAI, srv.URL)
		_, err := client.Prompt(t.Context(), Request{Model: "gpt-6", Prompt: testPrompt, Effort: EffortLow, DisableThinking: true})
		require.NoError(t, err)
		posts := fake.posts()
		require.Len(t, posts, 2)
		assert.Equal(t, map[string]any{"effort": "none"}, posts[0].body["reasoning"])
		assert.Equal(t, map[string]any{"effort": "low"}, posts[1].body["reasoning"])

		_, err = client.Prompt(t.Context(), Request{Model: "gpt-6", Prompt: testPrompt, Effort: EffortLow, DisableThinking: true})
		require.NoError(t, err)
		posts = fake.posts()
		require.Len(t, posts, 3, "the rejected setting isn't sent again")
		assert.Equal(t, map[string]any{"effort": "low"}, posts[2].body["reasoning"])
	})

	t.Run("a model without reasoning answers without it", func(t *testing.T) {
		resetCaches(t)
		fake, srv := newFakeProvider(t, rejected, unsupported, answered)
		client := newTestClient(ProviderOpenAI, srv.URL)
		_, err := client.Prompt(t.Context(), Request{Model: "gpt-6-chat", Prompt: testPrompt, Effort: EffortLow, DisableThinking: true})
		require.NoError(t, err)
		posts := fake.posts()
		require.Len(t, posts, 3)
		assert.NotContains(t, posts[2].body, "reasoning")

		_, err = client.Prompt(t.Context(), Request{Model: "gpt-6-chat", Prompt: testPrompt, Effort: EffortHigh})
		require.NoError(t, err)
		posts = fake.posts()
		require.Len(t, posts, 4)
		assert.NotContains(t, posts[3].body, "reasoning")
	})

	t.Run("a rejection without reasoning sent is an error", func(t *testing.T) {
		resetCaches(t)
		fake, srv := newFakeProvider(t, unsupported)
		_, err := newTestClient(ProviderOpenAI, srv.URL).Prompt(t.Context(), Request{Model: "gpt-6", Prompt: testPrompt, Effort: EffortLow})
		requireCategory(t, err, CategoryUnreadable)
		assert.Len(t, fake.posts(), 2)
	})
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
		"gpt-realtime", "gpt-4o-realtime-preview", "gpt-audio",
	} {
		assert.True(t, isOpenAINonTextModel(model), model)
	}
	for _, model := range []string{"gpt-6", "gpt-6-mini", "gpt-6-chat", "o5-mini", "ft:gpt-6:my-org::abc123", "ft:gpt-4o-mini:org:custom:id"} {
		assert.False(t, isOpenAINonTextModel(model), model)
	}
}
