package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Keep API keys on an AWS origin. A URL from a settings request must never turn
// Fleet into an arbitrary HTTP client, even for a dry run.
var bedrockOrigin = regexp.MustCompile(`^https://(bedrock-runtime\.[a-z]{2}(-[a-z]+)+-[0-9]+\.amazonaws\.com|bedrock-mantle\.[a-z]{2}(-[a-z]+)+-[0-9]+\.api\.aws)/?$`)

// ValidBaseURL reports whether an optional model API base URL is supported.
func ValidBaseURL(baseURL string) bool {
	return baseURL == "" || bedrockOrigin.MatchString(baseURL)
}

// NewWithBaseURL uses a regional Amazon Bedrock endpoint or, when omitted,
// the existing provider endpoint.
func NewWithBaseURL(provider Provider, apiKey, baseURL string) (Client, error) {
	if baseURL == "" {
		return New(provider, apiKey)
	}
	if !ValidBaseURL(baseURL) {
		return nil, errors.New("invalid AI provider base URL")
	}
	if provider != ProviderAnthropic && provider != ProviderOpenAI {
		return nil, errors.New("unsupported AI provider")
	}
	return &bedrockClient{
		provider: provider, apiKey: apiKey, httpClient: newHTTPClient(),
		baseURL: strings.TrimSuffix(baseURL, "/"),
		mantle:  strings.HasPrefix(baseURL, "https://bedrock-mantle."),
	}, nil
}

type bedrockClient struct {
	provider   Provider
	apiKey     string
	baseURL    string
	mantle     bool
	httpClient *http.Client
}

// Select the API for each model independently. Runtime uses geographic or
// global inference profiles. Mantle uses unprefixed model IDs, and its older
// GPT OSS models serve Responses at /v1 instead of /openai/v1.
func (c *bedrockClient) route(model string) (string, bool, error) {
	if err := checkModelID(model); err != nil {
		return "", false, err
	}
	id, profile := model, false
	if prefix, rest, ok := strings.Cut(model, "."); ok && slices.Contains([]string{"us", "us-gov", "eu", "apac", "global", "au", "jp", "ca", "in"}, prefix) {
		id, profile = rest, true
	}
	if !c.mantle || !profile {
		switch {
		case c.provider == ProviderAnthropic && strings.HasPrefix(id, "anthropic.claude-"):
			return c.baseURL + "/anthropic", profile, nil
		case c.provider == ProviderOpenAI && strings.HasPrefix(id, "openai.gpt-oss-"):
			if c.mantle {
				return c.baseURL, false, nil
			}
		case c.provider == ProviderOpenAI && strings.HasPrefix(id, "openai.gpt-"):
			return c.baseURL + "/openai", profile, nil
		}
	}
	return "", false, &Error{Category: CategoryModelNotFound}
}

// CheckSettings must never invoke a model, even in GitOps dry runs.
// Runtime exposes model metadata on the regional Bedrock control plane.
func (c *bedrockClient) CheckSettings(ctx context.Context, models ...string) (map[string]Category, error) {
	problems := map[string]Category{}
	for i, model := range models {
		if slices.Contains(models[:i], model) {
			continue
		}
		_, profile, err := c.route(model)
		if err != nil {
			problems[model] = CategoryModelNotFound
			continue
		}
		target := modelURL(c.baseURL, model)
		if !c.mantle {
			control := strings.Replace(c.baseURL, "bedrock-runtime.", "bedrock.", 1)
			path := "/foundation-models/"
			if profile {
				path = "/inference-profiles/"
			}
			target = control + path + url.PathEscape(model)
		}
		resp, err := send(ctx, c.httpClient, http.MethodGet, target, nil, map[string]string{"Authorization": "Bearer " + c.apiKey})
		if err != nil {
			return nil, err
		}
		if resp.statusCode == http.StatusNotFound || resp.statusCode == http.StatusBadRequest {
			problems[model] = CategoryModelNotFound
			continue
		}
		if resp.statusCode != http.StatusOK {
			return nil, anthropicError(resp)
		}
		var info struct {
			ID                 string `json:"id"`
			Status             string `json:"status"`
			InferenceProfileID string `json:"inferenceProfileId"`
			ModelDetails       struct {
				ID                      string   `json:"modelId"`
				OutputModalities        []string `json:"outputModalities"`
				InferenceTypesSupported []string `json:"inferenceTypesSupported"`
			} `json:"modelDetails"`
		}
		if err := json.Unmarshal(resp.body, &info); err != nil {
			return nil, &Error{Category: CategoryUnreadable, StatusCode: resp.statusCode}
		}
		switch {
		case c.mantle && info.ID == model:
			if info.Status != "available" {
				problems[model] = CategoryModelNotFound
			}
		case !c.mantle && profile && info.InferenceProfileID == model:
			if info.Status != "ACTIVE" {
				problems[model] = CategoryModelNotFound
			}
		case !c.mantle && !profile && info.ModelDetails.ID == model:
			if !slices.Contains(info.ModelDetails.InferenceTypesSupported, "ON_DEMAND") {
				problems[model] = CategoryModelNotFound
			} else if !slices.Contains(info.ModelDetails.OutputModalities, "TEXT") {
				problems[model] = CategoryNotTextModel
			}
		default:
			return nil, &Error{Category: CategoryUnreadable, StatusCode: resp.statusCode}
		}
	}
	return problems, nil
}

func (c *bedrockClient) Prompt(ctx context.Context, req Request) (*Response, error) {
	baseURL, _, err := c.route(req.Model)
	if err != nil {
		return nil, err
	}
	if c.provider == ProviderOpenAI {
		// GPT OSS requires reasoning. Mantle returns a failed response
		// with HTTP 200 for "none", so the usual 400 fallback cannot run.
		if req.DisableThinking && strings.HasPrefix(req.Model, "openai.gpt-oss-") {
			req.DisableThinking = false
			req.Effort = EffortLow
		}
		client := openAIClient{apiKey: c.apiKey, baseURL: baseURL, httpClient: c.httpClient, bedrock: true}
		return client.Prompt(ctx, req)
	}

	// Bedrock has no Anthropic model metadata endpoint. Use the same
	// per-model defaults as the direct client but preserve the invocation ID.
	client := anthropicClient{apiKey: c.apiKey, baseURL: baseURL, httpClient: c.httpClient, bedrock: true}
	settings := req
	_, settings.Model, _ = strings.Cut(req.Model, "anthropic.")
	body, headers := client.buildRequest(settings, nil)
	body.Model = req.Model
	body.Fallbacks = ""
	delete(headers, "anthropic-beta")
	return withRetry(ctx, req.RetryBefore, func() (*Response, error) {
		return client.prompt(ctx, req, body, headers)
	})
}
