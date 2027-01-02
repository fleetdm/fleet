package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
)

const anthropicVersion = "2023-06-01"

// Claude Sonnet 5.5's safety classifiers can decline benign security-adjacent prompts. Server-side fallback re-runs
// a "cyber" or "frontier_llm" decline on another model; other models don't accept it.
var anthropicServerSideFallbackModels = map[string]struct{}{"claude-sonnet-5-5": {}}

const anthropicServerSideFallbackBeta = "server-side-fallback-2026-07-01"

type anthropicClient struct {
	apiKey     string
	baseURL    string
	httpClient *http.Client
	bedrock    bool
}

// anthropicModelInfos caches what each model supports, for the life of the process, so a model that doesn't support
// a setting isn't sent it. Model capabilities don't depend on the key.
var anthropicModelInfos sync.Map // model ID -> *anthropicModelInfo

type anthropicModelInfo struct {
	Lifecycle    string                 `json:"lifecycle"`
	Capabilities *anthropicCapabilities `json:"capabilities"`
}

type anthropicCapabilities struct {
	Effort struct {
		Supported bool                       `json:"supported"`
		Low       anthropicCapabilitySupport `json:"low"`
		Medium    anthropicCapabilitySupport `json:"medium"`
		High      anthropicCapabilitySupport `json:"high"`
	} `json:"effort"`
	Thinking struct {
		Types struct {
			Disabled     anthropicCapabilitySupport `json:"disabled"`
			BetweenTools anthropicCapabilitySupport `json:"between_tools"`
		} `json:"types"`
	} `json:"thinking"`
}

type anthropicCapabilitySupport struct {
	Supported bool `json:"supported"`
}

func (c *anthropicClient) headers() map[string]string {
	return map[string]string{
		"x-api-key":         c.apiKey,
		"anthropic-version": anthropicVersion,
	}
}

// lookupModel is free, and confirms both the key and the model.
func (c *anthropicClient) lookupModel(ctx context.Context, model string) (*anthropicModelInfo, error) {
	resp, err := send(ctx, c.httpClient, http.MethodGet, modelURL(c.baseURL, model), nil, c.headers())
	if err != nil {
		return nil, err
	}
	if resp.statusCode != http.StatusOK {
		return nil, anthropicError(resp)
	}
	var info anthropicModelInfo
	if err := json.Unmarshal(resp.body, &info); err != nil {
		return nil, &Error{Category: CategoryUnreadable, StatusCode: resp.statusCode}
	}
	// A retired model is still listed, but requests naming it fail.
	if info.Lifecycle == "retired" {
		return nil, &Error{Category: CategoryModelNotFound, StatusCode: resp.statusCode}
	}
	return &info, nil
}

// modelInfo is the cached lookup. It's nil when the lookup failed for a reason the request itself might not hit,
// in which case the request goes ahead without it.
func (c *anthropicClient) modelInfo(ctx context.Context, model string) (*anthropicModelInfo, error) {
	if cached, ok := anthropicModelInfos.Load(model); ok {
		return cached.(*anthropicModelInfo), nil
	}
	info, err := c.lookupModel(ctx, model)
	if llmErr, ok := errors.AsType[*Error](err); ok {
		switch llmErr.Category {
		case CategoryInvalidKey, CategoryNoAccess, CategoryModelNotFound:
			return nil, err
		}
		if llmErr.cause != nil {
			return nil, err
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	anthropicModelInfos.Store(model, info)
	return info, nil
}

func (c *anthropicClient) CheckSettings(ctx context.Context, models ...string) (map[string]Category, error) {
	problems := map[string]Category{}
	checked := map[string]struct{}{}
	checkedKey := false
	for _, model := range models {
		if _, ok := checked[model]; ok {
			continue
		}
		checked[model] = struct{}{}
		if err := checkModelID(model); err != nil {
			problems[model] = CategoryModelNotFound
			continue
		}
		info, err := c.lookupModel(ctx, model)
		if llmErr, ok := errors.AsType[*Error](err); ok {
			switch {
			case llmErr.Category == CategoryModelNotFound:
				problems[model] = CategoryModelNotFound
				checkedKey = true
				continue
			// The model was found, with a record this client can't read, so it's only not cached.
			case llmErr.Category == CategoryUnreadable && llmErr.StatusCode == http.StatusOK:
				checkedKey = true
				continue
			}
		}
		if err != nil {
			return nil, err
		}
		checkedKey = true
		anthropicModelInfos.Store(model, info)
	}
	if !checkedKey {
		if err := c.checkKey(ctx); err != nil {
			return nil, err
		}
	}
	return problems, nil
}

// checkKey confirms the key when no model lookup did.
func (c *anthropicClient) checkKey(ctx context.Context) error {
	resp, err := send(ctx, c.httpClient, http.MethodGet, c.baseURL+"/v1/models?limit=1", nil, c.headers())
	if err != nil {
		return err
	}
	if resp.statusCode != http.StatusOK {
		return anthropicError(resp)
	}
	return nil
}

type anthropicSystemBlock struct {
	Type         string                 `json:"type"`
	Text         string                 `json:"text"`
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
}

type anthropicCacheControl struct {
	Type string `json:"type"`
	TTL  string `json:"ttl"`
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type anthropicRequest struct {
	Model        string             `json:"model"`
	MaxTokens    int                `json:"max_tokens"`
	System       any                `json:"system,omitempty"`
	Messages     []anthropicMessage `json:"messages"`
	OutputConfig *anthropicEffort   `json:"output_config,omitempty"`
	Thinking     *anthropicThinking `json:"thinking,omitempty"`
	Fallbacks    string             `json:"fallbacks,omitempty"`
}

type anthropicEffort struct {
	Effort string `json:"effort"`
}

type anthropicThinking struct {
	Type string `json:"type"`
}

type anthropicResponse struct {
	Type    string `json:"type"`
	Role    string `json:"role"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StopReason string `json:"stop_reason"`
	Usage      struct {
		InputTokens              int `json:"input_tokens"`
		OutputTokens             int `json:"output_tokens"`
		CacheReadInputTokens     int `json:"cache_read_input_tokens"`
		CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	} `json:"usage"`
}

func (c *anthropicClient) Prompt(ctx context.Context, req Request) (*Response, error) {
	if err := checkModelID(req.Model); err != nil {
		return nil, err
	}
	info, err := c.modelInfo(ctx, req.Model)
	if err != nil {
		return nil, err
	}
	body, headers := c.buildRequest(req, info)
	return withRetry(ctx, req.RetryBefore, func() (*Response, error) {
		return c.prompt(ctx, req, body, headers)
	})
}

func (c *anthropicClient) buildRequest(req Request, info *anthropicModelInfo) (anthropicRequest, map[string]string) {
	maxTokens := req.MaxOutputTokens
	if maxTokens == 0 {
		maxTokens = defaultMaxOutputTokens
	}
	body := anthropicRequest{
		Model:     req.Model,
		MaxTokens: maxTokens,
		Messages:  []anthropicMessage{{Role: "user", Content: promptText(req)}},
	}
	switch {
	case req.CachedSystemPrompt != "":
		// The breakpoint goes on the system prompt rather than top-level automatic caching, which would put it after
		// the per-request message and write an entry no later request reads.
		blocks := []anthropicSystemBlock{{Type: "text", Text: req.CachedSystemPrompt, CacheControl: &anthropicCacheControl{Type: "ephemeral", TTL: "1h"}}}
		if req.SystemPrompt != "" {
			blocks = append(blocks, anthropicSystemBlock{Type: "text", Text: req.SystemPrompt})
		}
		body.System = blocks
	case req.SystemPrompt != "":
		body.System = req.SystemPrompt
	}
	if req.Effort != "" && anthropicSupportsEffort(req.Model, req.Effort, info) {
		body.OutputConfig = &anthropicEffort{Effort: req.Effort}
	}
	if req.DisableThinking {
		if thinkingType := anthropicThinkingOff(req.Model, info); thinkingType != "" {
			body.Thinking = &anthropicThinking{Type: thinkingType}
		}
	}

	headers := c.headers()
	if _, ok := anthropicServerSideFallbackModels[req.Model]; ok {
		body.Fallbacks = "default"
		headers["anthropic-beta"] = anthropicServerSideFallbackBeta
	}
	return body, headers
}

// Without capability metadata, omit effort on Haiku 4.5 and Sonnet 4.5, including dated model IDs.
func anthropicSupportsEffort(model, effort string, info *anthropicModelInfo) bool {
	if info == nil || info.Capabilities == nil {
		return !strings.HasPrefix(model, "claude-haiku-4-5") && !strings.HasPrefix(model, "claude-sonnet-4-5")
	}
	levels := info.Capabilities.Effort
	switch effort {
	case EffortLow:
		return levels.Supported && levels.Low.Supported
	case EffortMedium:
		return levels.Supported && levels.Medium.Supported
	case EffortHigh:
		return levels.Supported && levels.High.Supported
	}
	return false
}

// anthropicThinkingOff returns the lowest supported thinking mode, or empty to use the model's default.
func anthropicThinkingOff(model string, info *anthropicModelInfo) string {
	if info == nil || info.Capabilities == nil {
		if strings.HasPrefix(model, "claude-haiku-4-5") {
			return "" // Haiku 4.5 only thinks when asked to.
		}
		switch model {
		case "claude-sonnet-5-5":
			return "between_tools"
		case "claude-opus-5-5", "claude-opus-5-6", "claude-sonnet-5-6",
			"claude-fable-5", "claude-fable-5-1", "claude-fable-5-2",
			"claude-mythos-5", "claude-mythos-5-1", "claude-mythos-5-2":
			// These models require adaptive thinking and reject "disabled".
			return ""
		}
		return "disabled"
	}
	types := info.Capabilities.Thinking.Types
	switch {
	case types.Disabled.Supported:
		return "disabled"
	case types.BetweenTools.Supported:
		return "between_tools"
	}
	return ""
}

func (c *anthropicClient) prompt(ctx context.Context, req Request, body anthropicRequest, headers map[string]string) (*Response, error) {
	resp, err := send(ctx, c.httpClient, http.MethodPost, c.baseURL+"/v1/messages", body, headers)
	if err != nil {
		return nil, err
	}
	if resp.statusCode != http.StatusOK {
		return nil, anthropicError(resp)
	}

	var answer anthropicResponse
	if err := json.Unmarshal(resp.body, &answer); err != nil {
		return nil, &Error{Category: CategoryUnreadable, StatusCode: resp.statusCode, ModelAnswered: true}
	}
	if answer.StopReason == "refusal" {
		return nil, &Error{Category: CategoryRefused, StatusCode: resp.statusCode, ModelAnswered: true}
	}
	usage := Usage{
		InputTokens:      answer.Usage.InputTokens,
		OutputTokens:     answer.Usage.OutputTokens,
		CacheReadTokens:  answer.Usage.CacheReadInputTokens,
		CacheWriteTokens: answer.Usage.CacheCreationInputTokens,
	}
	if c.bedrock && (answer.Type != "message" || answer.Role != "assistant" ||
		(answer.StopReason != "end_turn" && answer.StopReason != "stop_sequence")) {
		return nil, &Error{Category: CategoryUnreadable, StatusCode: resp.statusCode, ModelAnswered: true}
	}
	// Bedrock may split a single answer across text blocks interspersed with thinking.
	var text strings.Builder
	for _, block := range answer.Content {
		if block.Type != "text" {
			continue
		}
		if !c.bedrock {
			return answerFrom(req, block.Text, usage, resp.statusCode)
		}
		text.WriteString(block.Text)
	}
	if text.Len() == 0 {
		return nil, &Error{Category: CategoryUnreadable, StatusCode: resp.statusCode, ModelAnswered: true}
	}
	return answerFrom(req, text.String(), usage, resp.statusCode)
}

type anthropicErrorBody struct {
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Details struct {
			ErrorCode string `json:"error_code"`
		} `json:"details"`
	} `json:"error"`
}

// anthropicError maps an error response to a category, from its status, type, and code. The message is only read
// where Anthropic gives nothing else to go on, and is never kept.
func anthropicError(resp *apiResponse) error {
	var body anthropicErrorBody
	_ = json.Unmarshal(resp.body, &body)
	code := body.Error.Details.ErrorCode
	message := strings.ToLower(body.Error.Message)

	category := CategoryUnreadable
	switch {
	case resp.statusCode == http.StatusUnauthorized:
		category = CategoryInvalidKey
	case resp.statusCode == http.StatusForbidden:
		category = CategoryNoAccess
	case resp.statusCode == http.StatusPaymentRequired,
		(resp.statusCode == http.StatusTooManyRequests || resp.statusCode == http.StatusBadRequest) && strings.Contains(code, "spend_limit"):
		category = CategoryNoCredits
	// A credit balance that's too low, or a spend limit the organization set, is a 400.
	case resp.statusCode == http.StatusBadRequest && (strings.Contains(message, "credit balance") || strings.Contains(message, "spend limit")):
		category = CategoryNoCredits
	case resp.statusCode == http.StatusNotFound:
		category = CategoryModelNotFound
	case resp.statusCode == http.StatusTooManyRequests:
		category = CategoryRateLimited
	// Includes 529, overloaded.
	case resp.statusCode >= http.StatusInternalServerError:
		category = CategoryUnreachable
	}
	return &Error{Category: category, StatusCode: resp.statusCode}
}
