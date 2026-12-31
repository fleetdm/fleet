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
	const govURL = "https://bedrock-runtime.us-gov-west-1.amazonaws.com"
	const govClaude = "us-gov.anthropic.claude-sonnet-5-5"
	const sonnet45 = "us.anthropic.claude-sonnet-4-5-20250929-v1:0"
	const sonnet46 = "us.anthropic.claude-sonnet-4-6"
	for _, tc := range []struct {
		name                                   string
		provider                               Provider
		baseURL, model, lookup, invoke, effort string
	}{
		{"Claude profile", ProviderAnthropic, runtimeURL, testClaude, "https://bedrock.us-east-1.amazonaws.com/inference-profiles/" + testClaude, runtimeURL + "/anthropic/v1/messages", ""},
		{"GovCloud Claude profile", ProviderAnthropic, govURL, govClaude, "https://bedrock.us-gov-west-1.amazonaws.com/inference-profiles/" + govClaude, govURL + "/anthropic/v1/messages", ""},
		{"Sonnet 4.5", ProviderAnthropic, runtimeURL, sonnet45, "https://bedrock.us-east-1.amazonaws.com/inference-profiles/" + sonnet45, runtimeURL + "/anthropic/v1/messages", ""},
		{"Sonnet 4.6", ProviderAnthropic, runtimeURL, sonnet46, "https://bedrock.us-east-1.amazonaws.com/inference-profiles/" + sonnet46, runtimeURL + "/anthropic/v1/messages", "low"},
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
							assert.NotContains(t, body, "thinking")
						}
						switch tc.model {
						case sonnet45:
							assert.NotContains(t, body, "output_config")
						case sonnet46:
							assert.Equal(t, map[string]any{"effort": tc.effort}, body["output_config"])
						case govClaude:
							assert.Equal(t, map[string]any{"type": "between_tools"}, body["thinking"])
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

func TestBedrockRequiredThinking(t *testing.T) {
	for _, model := range []string{
		"global.anthropic.claude-opus-5-5", "anthropic.claude-opus-5-6", "anthropic.claude-sonnet-5-6",
		"anthropic.claude-fable-5", "anthropic.claude-fable-5-1", "anthropic.claude-fable-5-2",
		"anthropic.claude-mythos-5", "anthropic.claude-mythos-5-1", "anthropic.claude-mythos-5-2",
	} {
		t.Run(model, func(t *testing.T) {
			const reply = `{"type":"message","role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"{}"}]}`
			fake, srv := newFakeProvider(t, fakeResponse{status: http.StatusOK, body: reply})
			client := bedrockClient{provider: ProviderAnthropic, baseURL: srv.URL, httpClient: srv.Client()}
			_, err := client.Prompt(t.Context(), Request{Model: model, Prompt: testPrompt, Effort: EffortLow, DisableThinking: true})
			require.NoError(t, err)
			posts := fake.posts()
			require.Len(t, posts, 1)
			assert.Equal(t, model, posts[0].body["model"])
			assert.NotContains(t, posts[0].body, "thinking")
			assert.Equal(t, map[string]any{"effort": EffortLow}, posts[0].body["output_config"])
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

func TestBedrockMetadataFailures(t *testing.T) {
	const model = "anthropic.claude-test"
	for _, tc := range []struct {
		name, baseURL, model string
		status               int
		body                 string
		problem, failure     Category
	}{
		{"unknown model", mantleURL, model, 404, "", CategoryModelNotFound, ""},
		{"unavailable model", mantleURL, model, 200, `{"id":"anthropic.claude-test","status":"unavailable"}`, CategoryModelNotFound, ""},
		{"inactive profile", runtimeURL, testClaude, 200, `{"inferenceProfileId":"` + testClaude + `","status":"INACTIVE"}`, CategoryModelNotFound, ""},
		{"image only", runtimeURL, model, 200, `{"modelDetails":{"modelId":"anthropic.claude-test","inferenceTypesSupported":["ON_DEMAND"],"outputModalities":["IMAGE"]}}`, CategoryNotTextModel, ""},
		{"wrong model", mantleURL, model, 200, `{"id":"other","status":"available"}`, "", CategoryUnreadable},
		{"invalid JSON", runtimeURL, model, 200, "{", "", CategoryUnreadable},
		{"no access", runtimeURL, model, 403, "", "", CategoryNoAccess},
		{"connection failed", runtimeURL, model, 0, "", "", CategoryUnreachable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := NewWithBaseURL(ProviderAnthropic, testAPIKey, tc.baseURL)
			require.NoError(t, err)
			client.(*bedrockClient).httpClient.Transport = bedrockTransport(func(r *http.Request) (*http.Response, error) {
				assert.Equal(t, http.MethodGet, r.Method)
				if tc.status == 0 {
					return nil, errors.New("offline")
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body)), Request: r}, nil
			})
			problems, err := client.CheckSettings(t.Context(), tc.model)
			if tc.failure != "" {
				requireCategory(t, err, tc.failure)
				assert.Empty(t, problems)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, map[string]Category{tc.model: tc.problem}, problems)
		})
	}
}

func TestBedrockRejectsIncompleteResponse(t *testing.T) {
	client, err := NewWithBaseURL(ProviderOpenAI, testAPIKey, mantleURL)
	require.NoError(t, err)
	client.(*bedrockClient).httpClient.Transport = bedrockTransport(func(r *http.Request) (*http.Response, error) {
		reply := `{"status":"failed","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"{}"}]}]}`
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
	direct, err := NewWithBaseURL(ProviderAnthropic, testAPIKey, "")
	require.NoError(t, err)
	assert.Equal(t, anthropicBaseURL, direct.(*anthropicClient).baseURL)
	_, err = NewWithBaseURL("unknown", testAPIKey, runtimeURL)
	require.Error(t, err)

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
