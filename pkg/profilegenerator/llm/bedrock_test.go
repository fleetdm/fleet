package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	runtimeURL = "https://bedrock-runtime.us-east-1.amazonaws.com"
	mantleURL  = "https://bedrock-mantle.us-east-1.api.aws"
	testClaude = "us.anthropic.claude-haiku-4-5-20251001-v1:0"
)

type bedrockTransport func(*http.Request) (*http.Response, error)

func (f bedrockTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestBedrockModelRoutes(t *testing.T) {
	for _, tc := range []struct {
		name                                   string
		provider                               Provider
		baseURL, model, lookup, invoke, effort string
	}{
		{"Claude profile", ProviderAnthropic, runtimeURL, testClaude, "https://bedrock.us-east-1.amazonaws.com/inference-profiles/" + testClaude, runtimeURL + "/anthropic/v1/messages", ""},
		{"Claude direct", ProviderAnthropic, runtimeURL, "anthropic.claude-test", "https://bedrock.us-east-1.amazonaws.com/foundation-models/anthropic.claude-test", runtimeURL + "/anthropic/v1/messages", ""},
		{"Mantle Claude", ProviderAnthropic, mantleURL, "anthropic.claude-haiku-4-5", mantleURL + "/v1/models/anthropic.claude-haiku-4-5", mantleURL + "/anthropic/v1/messages", ""},
		{"GPT profile", ProviderOpenAI, runtimeURL, "us.openai.gpt-5.4", "https://bedrock.us-east-1.amazonaws.com/inference-profiles/us.openai.gpt-5.4", runtimeURL + "/openai/v1/responses", "none"},
		{"Mantle GPT", ProviderOpenAI, mantleURL, "openai.gpt-5.4", mantleURL + "/v1/models/openai.gpt-5.4", mantleURL + "/openai/v1/responses", "none"},
		{"Mantle GPT OSS", ProviderOpenAI, mantleURL, "openai.gpt-oss-20b", mantleURL + "/v1/models/openai.gpt-oss-20b", mantleURL + "/v1/responses", "low"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := NewWithBaseURL(tc.provider, testAPIKey, tc.baseURL+"/")
			require.NoError(t, err)
			var requests []string
			client.(*bedrockClient).httpClient.Transport = bedrockTransport(func(r *http.Request) (*http.Response, error) {
				requests = append(requests, r.Method+" "+r.URL.String())
				reply := `{"id":"` + tc.model + `","status":"available"}`
				if r.Method == http.MethodGet {
					assert.Equal(t, "Bearer "+testAPIKey, r.Header.Get("Authorization"))
					assert.Empty(t, r.Header.Get("X-Api-Key"))
					if strings.Contains(r.URL.Path, "inference-profiles") {
						reply = `{"inferenceProfileId":"` + tc.model + `","status":"ACTIVE"}`
					}
					if strings.Contains(r.URL.Path, "foundation-models") {
						reply = `{"modelDetails":{"modelId":"` + tc.model + `","outputModalities":["TEXT"],"inferenceTypesSupported":["ON_DEMAND"]}}`
					}
				} else {
					var body map[string]any
					require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
					require.NoError(t, r.Body.Close())
					assert.Equal(t, tc.model, body["model"])
					if tc.provider == ProviderAnthropic {
						assert.Equal(t, testAPIKey, r.Header.Get("X-Api-Key"))
						assert.Equal(t, "2023-06-01", r.Header.Get("Anthropic-Version"))
						assert.Empty(t, r.Header.Get("Authorization"))
						if strings.Contains(tc.model, "haiku-4-5") {
							assert.NotContains(t, body, "output_config")
						}
						reply = `{"type":"message","role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"{}"}],"usage":{"input_tokens":55,"output_tokens":2}}`
					} else {
						assert.Equal(t, "Bearer "+testAPIKey, r.Header.Get("Authorization"))
						assert.Equal(t, false, body["store"])
						assert.NotContains(t, body, "service_tier")
						assert.NotContains(t, body, "prompt_cache_options")
						assert.NotContains(t, body, "prompt_cache_key")
						assert.Equal(t, map[string]any{"effort": tc.effort}, body["reasoning"])
						if tc.model == "openai.gpt-oss-20b" {
							assert.NotContains(t, body, "instructions")
							messages, err := json.Marshal(body["input"])
							require.NoError(t, err)
							var input []openAIMessage
							require.NoError(t, json.Unmarshal(messages, &input))
							assert.Equal(t, []openAIMessage{
								{Type: "message", Role: "developer", Content: []openAIInputText{{Type: "input_text", Text: "shared\n\nprivate"}}},
								{Type: "message", Role: "user", Content: []openAIInputText{{Type: "input_text", Text: testPrompt + jsonPromptSuffix}}},
							}, input)
						} else {
							assert.Equal(t, "shared\n\nprivate", body["instructions"])
						}
						reply = `{"status":"completed","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"{}"}]}],"usage":{"input_tokens":55,"output_tokens":2}}`
					}
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(reply)), Request: r}, nil
			})
			problems, err := client.CheckSettings(t.Context(), tc.model, tc.model)
			require.NoError(t, err)
			assert.Empty(t, problems)
			require.Equal(t, []string{"GET " + tc.lookup}, requests)
			got, err := client.Prompt(t.Context(), Request{Model: tc.model, CachedSystemPrompt: "shared", SystemPrompt: "private", Prompt: testPrompt, Effort: EffortLow, DisableThinking: true})
			require.NoError(t, err)
			assert.JSONEq(t, "{}", string(got.JSON))
			assert.Equal(t, Usage{InputTokens: 55, OutputTokens: 2}, got.Usage)
			assert.Equal(t, []string{"GET " + tc.lookup, "POST " + tc.invoke}, requests)
		})
	}
}

func TestBedrockProfileRequired(t *testing.T) {
	client, err := NewWithBaseURL(ProviderAnthropic, testAPIKey, runtimeURL)
	require.NoError(t, err)
	bare := strings.TrimPrefix(testClaude, "us.")
	client.(*bedrockClient).httpClient.Transport = bedrockTransport(func(r *http.Request) (*http.Response, error) {
		assert.Equal(t, http.MethodGet, r.Method)
		reply := `{"modelDetails":{"modelId":"` + bare + `","outputModalities":["TEXT"],"inferenceTypesSupported":["INFERENCE_PROFILE"]}}`
		if r.URL.Path == "/inference-profiles/"+testClaude {
			reply = `{"inferenceProfileId":"` + testClaude + `","status":"ACTIVE"}`
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(reply)), Request: r}, nil
	})
	problems, err := client.CheckSettings(t.Context(), bare, testClaude)
	require.NoError(t, err)
	assert.Equal(t, map[string]Category{bare: CategoryModelNotFound}, problems)
}

func TestBedrockRejectsIncompleteResponse(t *testing.T) {
	client, err := NewWithBaseURL(ProviderOpenAI, testAPIKey, mantleURL)
	require.NoError(t, err)
	client.(*bedrockClient).httpClient.Transport = bedrockTransport(func(r *http.Request) (*http.Response, error) {
		reply := `{"status":"failed","output":[{"type":"message","content":[{"type":"output_text","text":"{}"}]}]}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(reply)), Request: r}, nil
	})
	answer, err := client.Prompt(t.Context(), Request{Model: "openai.gpt-oss-20b", Prompt: testPrompt})
	require.Error(t, err)
	assert.Nil(t, answer)
}

func TestBedrockMissingTextAnswer(t *testing.T) {
	client, err := NewWithBaseURL(ProviderOpenAI, testAPIKey, mantleURL)
	require.NoError(t, err)
	client.(*bedrockClient).httpClient.Transport = bedrockTransport(func(r *http.Request) (*http.Response, error) {
		reply := `{"status":"completed","output":[{"type":"reasoning","status":"completed"}]}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(reply)), Request: r}, nil
	})
	answer, err := client.Prompt(t.Context(), Request{Model: "openai.gpt-oss-20b", Prompt: testPrompt, TextAnswer: true})
	require.Error(t, err)
	assert.Nil(t, answer)
}

func TestBedrockAnswerBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name     string
		provider Provider
		model    string
		reply    string
		want     string
	}{
		{"Claude token limit", ProviderAnthropic, testClaude, `{"type":"message","role":"assistant","stop_reason":"max_tokens","content":[{"type":"text","text":"{}"}]}`, ""},
		{"Claude user input", ProviderAnthropic, testClaude, `{"type":"message","role":"user","stop_reason":"end_turn","content":[{"type":"text","text":"{}"}]}`, ""},
		{"Claude multiple blocks", ProviderAnthropic, testClaude, `{"type":"message","role":"assistant","stop_reason":"end_turn","content":[{"type":"thinking","thinking":"private"},{"type":"text","text":"first "},{"type":"text","text":"second"}]}`, "first second"},
		{"GPT incomplete message", ProviderOpenAI, "us.openai.gpt-5.4", `{"status":"completed","output":[{"type":"message","role":"assistant","status":"incomplete","content":[{"type":"output_text","text":"{}"}]}]}`, ""},
		{"GPT user input", ProviderOpenAI, "us.openai.gpt-5.4", `{"status":"completed","output":[{"type":"message","role":"user","status":"completed","content":[{"type":"output_text","text":"{}"}]}]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := NewWithBaseURL(tc.provider, testAPIKey, runtimeURL)
			require.NoError(t, err)
			client.(*bedrockClient).httpClient.Transport = bedrockTransport(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.reply)), Request: r}, nil
			})
			answer, err := client.Prompt(t.Context(), Request{Model: tc.model, Prompt: testPrompt, TextAnswer: tc.want != ""})
			if tc.want == "" {
				require.Error(t, err)
				assert.Nil(t, answer)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, answer.Text)
		})
	}
}

func TestBedrockDestinations(t *testing.T) {
	for _, base := range []string{
		"http://bedrock-runtime.us-east-1.amazonaws.com",
		"https://bedrock-runtime.us-east-1.amazonaws.com.example.com",
		"https://user@bedrock-runtime.us-east-1.amazonaws.com",
		"https://bedrock-mantle.us-east-1.amazonaws.com",
		"https://bedrock-runtime.us-east-1.api.aws",
		"https://127.0.0.1", "https://localhost", runtimeURL + ":8443", runtimeURL + "?key=secret", runtimeURL + "/../", runtimeURL + "#token",
	} {
		_, err := NewWithBaseURL(ProviderOpenAI, testAPIKey, base)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), base)
	}
	for _, base := range []string{runtimeURL, mantleURL} {
		c, err := NewWithBaseURL(ProviderOpenAI, testAPIKey, base)
		require.NoError(t, err)
		c.(*bedrockClient).httpClient.Transport = bedrockTransport(func(*http.Request) (*http.Response, error) {
			t.Fatal("invalid model reached HTTP")
			return nil, errors.New("unexpected request")
		})
		for _, model := range []string{"../other", testClaude, "other-model", "openai.gpt-a/b"} {
			problems, err := c.CheckSettings(t.Context(), model)
			require.NoError(t, err)
			require.Equal(t, CategoryModelNotFound, problems[model])
			_, err = c.Prompt(context.Background(), Request{Model: model})
			require.Error(t, err)
		}
	}
}
