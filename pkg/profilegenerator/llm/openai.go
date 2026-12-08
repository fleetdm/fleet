package llm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
)

type openAIClient struct {
	apiKey     string
	baseURL    string
	httpClient *http.Client
}

// OpenAI's model records don't say which models generate text, so models from families that can't are recognized by
// name. It's best effort: a model this misses fails at generation, as model not found.
var (
	openAINonTextModelPrefixes = []string{
		"text-embedding-", "tts-", "whisper-", "dall-e-", "gpt-image-", "chatgpt-image-", "sora-",
		"omni-moderation-", "text-moderation-", "gpt-realtime", "gpt-audio", "gpt-live",
	}
	openAINonTextModelInfixes = []string{"-realtime", "-transcribe", "-tts"}
)

func isOpenAINonTextModel(model string) bool {
	// A fine-tuned model is always a fine-tuned text model.
	if strings.HasPrefix(model, "ft:") {
		return false
	}
	for _, prefix := range openAINonTextModelPrefixes {
		if strings.HasPrefix(model, prefix) {
			return true
		}
	}
	for _, infix := range openAINonTextModelInfixes {
		if strings.Contains(model, infix) {
			return true
		}
	}
	return false
}

// openAIReasoningSupport caches, for the life of the process, the reasoning settings each model rejected, so they
// aren't sent again. OpenAI has no free way to ask a model what it supports.
var openAIReasoningSupport sync.Map // model ID -> openAIReasoningLimits

// openAIReasoningSupportWrites serializes merges, so requests that learn about one model at once all keep what they
// learned.
var openAIReasoningSupportWrites sync.Mutex

type openAIReasoningLimits struct {
	// noNone and noMinimal: the model rejects these reasoning efforts, the ways thinking is turned off or kept to
	// a minimum.
	noNone    bool
	noMinimal bool
	// noReasoning: the model rejects reasoning settings altogether.
	noReasoning bool
}

func (c *openAIClient) headers() map[string]string {
	return map[string]string{"Authorization": "Bearer " + c.apiKey}
}

func (c *openAIClient) CheckSettings(ctx context.Context, models ...string) (map[string]Category, error) {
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
		resp, err := send(ctx, c.httpClient, http.MethodGet, modelURL(c.baseURL, model), nil, c.headers())
		if err != nil {
			return nil, err
		}
		if resp.statusCode != http.StatusOK {
			err := openAIError(resp)
			if llmErr, ok := errors.AsType[*Error](err); ok && llmErr.Category == CategoryModelNotFound {
				problems[model] = CategoryModelNotFound
				checkedKey = true
				continue
			}
			return nil, err
		}
		checkedKey = true
		if isOpenAINonTextModel(model) {
			problems[model] = CategoryNotTextModel
		}
	}
	if !checkedKey {
		resp, err := send(ctx, c.httpClient, http.MethodGet, c.baseURL+"/v1/models", nil, c.headers())
		if err != nil {
			return nil, err
		}
		if resp.statusCode != http.StatusOK {
			return nil, openAIError(resp)
		}
	}
	return problems, nil
}

type openAIRequest struct {
	Model           string `json:"model"`
	Instructions    string `json:"instructions,omitempty"`
	Input           string `json:"input"`
	MaxOutputTokens int    `json:"max_output_tokens"`
	PromptCacheKey  string `json:"prompt_cache_key,omitempty"`
	// Always sent: OpenAI keeps responses by default.
	Store     bool             `json:"store"`
	Reasoning *openAIReasoning `json:"reasoning,omitempty"`
}

type openAIReasoning struct {
	Effort string `json:"effort"`
}

type openAIResponse struct {
	Status            string `json:"status"`
	IncompleteDetails *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Output []openAIOutputItem `json:"output"`
	Usage  struct {
		InputTokens        int `json:"input_tokens"`
		OutputTokens       int `json:"output_tokens"`
		InputTokensDetails struct {
			CachedTokens     int `json:"cached_tokens"`
			CacheWriteTokens int `json:"cache_write_tokens"`
		} `json:"input_tokens_details"`
	} `json:"usage"`
}

type openAIOutputItem struct {
	Type string `json:"type"`
	// Phase is "commentary" for an interim message and "final_answer" for the answer, on models that send it.
	Phase   string `json:"phase"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

// answerMessage is the message that holds the answer: the final answer on models that mark phases, otherwise the
// first message that isn't commentary.
func answerMessage(output []openAIOutputItem) *openAIOutputItem {
	var firstMessage *openAIOutputItem
	for i := range output {
		item := &output[i]
		if item.Type != "message" {
			continue
		}
		if item.Phase == "final_answer" {
			return item
		}
		if firstMessage == nil && item.Phase != "commentary" {
			firstMessage = item
		}
	}
	return firstMessage
}

func (c *openAIClient) Prompt(ctx context.Context, req Request) (*Response, error) {
	if err := checkModelID(req.Model); err != nil {
		return nil, err
	}
	return withRetry(ctx, req.RetryBefore, func() (*Response, error) {
		return c.promptWithSupportedReasoning(ctx, req)
	})
}

// promptWithSupportedReasoning drops a reasoning setting the model rejects, and remembers that, so the request
// still gets an answer and later requests don't fail first.
func (c *openAIClient) promptWithSupportedReasoning(ctx context.Context, req Request) (*Response, error) {
	for {
		var limits openAIReasoningLimits
		if cached, ok := openAIReasoningSupport.Load(req.Model); ok {
			limits = cached.(openAIReasoningLimits)
		}
		body := c.buildRequest(req, limits)
		resp, err := c.prompt(ctx, body)
		rejected, ok := errors.AsType[*openAIReasoningRejected](err)
		if !ok {
			return resp, err
		}
		if body.Reasoning == nil {
			return nil, rejected.err
		}
		var learned openAIReasoningLimits
		switch {
		// The model takes no reasoning setting at all, rather than not this value.
		case rejected.parameterUnsupported:
			learned.noReasoning = true
		case body.Reasoning.Effort == "none":
			learned.noNone = true
		case body.Reasoning.Effort == "minimal":
			learned.noMinimal = true
		default:
			learned.noReasoning = true
		}
		rememberReasoningLimits(req.Model, learned)
	}
}

// rememberReasoningLimits adds what a request learned to what's already known about the model, rather than
// replacing it with the limits that request started from.
func rememberReasoningLimits(model string, learned openAIReasoningLimits) {
	openAIReasoningSupportWrites.Lock()
	defer openAIReasoningSupportWrites.Unlock()
	var limits openAIReasoningLimits
	if cached, ok := openAIReasoningSupport.Load(model); ok {
		limits = cached.(openAIReasoningLimits)
	}
	limits.noNone = limits.noNone || learned.noNone
	limits.noMinimal = limits.noMinimal || learned.noMinimal
	limits.noReasoning = limits.noReasoning || learned.noReasoning
	openAIReasoningSupport.Store(model, limits)
}

func (c *openAIClient) buildRequest(req Request, limits openAIReasoningLimits) openAIRequest {
	maxTokens := req.MaxOutputTokens
	if maxTokens == 0 {
		maxTokens = defaultMaxOutputTokens
	}
	// OpenAI caches the start of every prompt by itself, so the stable part goes first and unchanged.
	var instructions []string
	for _, part := range []string{req.CachedSystemPrompt, req.SystemPrompt} {
		if part != "" {
			instructions = append(instructions, part)
		}
	}
	body := openAIRequest{
		Model:           req.Model,
		Instructions:    strings.Join(instructions, "\n\n"),
		Input:           req.Prompt + jsonPromptSuffix,
		MaxOutputTokens: maxTokens,
		Store:           false,
	}
	// Models before GPT-5.6 only reuse a cached prefix for requests that share a key.
	if req.CachedSystemPrompt != "" {
		sum := sha256.Sum256([]byte(req.CachedSystemPrompt))
		body.PromptCacheKey = "fleet-" + hex.EncodeToString(sum[:16])
	}

	// OpenAI turns thinking off with reasoning effort "none". Models without it, such as GPT-5, have "minimal".
	effort := req.Effort
	switch {
	case req.DisableThinking && !limits.noNone:
		effort = "none"
	case req.DisableThinking && !limits.noMinimal:
		effort = "minimal"
	}
	if effort != "" && !limits.noReasoning {
		body.Reasoning = &openAIReasoning{Effort: effort}
	}
	return body
}

// openAIReasoningRejected is a request the model rejected for its reasoning setting.
type openAIReasoningRejected struct {
	err                  error
	parameterUnsupported bool
}

func (e *openAIReasoningRejected) Error() string { return e.err.Error() }

func (c *openAIClient) prompt(ctx context.Context, body openAIRequest) (*Response, error) {
	resp, err := send(ctx, c.httpClient, http.MethodPost, c.baseURL+"/v1/responses", body, c.headers())
	if err != nil {
		return nil, err
	}
	if resp.statusCode != http.StatusOK {
		if body := parseOpenAIError(resp).Error; resp.statusCode == http.StatusBadRequest && strings.HasPrefix(body.Param, "reasoning") {
			return nil, &openAIReasoningRejected{err: openAIError(resp), parameterUnsupported: body.Code == "unsupported_parameter"}
		}
		return nil, openAIError(resp)
	}

	var answer openAIResponse
	if err := json.Unmarshal(resp.body, &answer); err != nil {
		return nil, &Error{Category: CategoryUnreadable, StatusCode: resp.statusCode, ModelAnswered: true}
	}
	if answer.IncompleteDetails != nil && answer.IncompleteDetails.Reason == "content_filter" {
		return nil, &Error{Category: CategoryRefused, StatusCode: resp.statusCode, ModelAnswered: true}
	}
	// The answer's text can come in more than one part.
	var text strings.Builder
	if message := answerMessage(answer.Output); message != nil {
		for _, content := range message.Content {
			switch content.Type {
			case "refusal":
				return nil, &Error{Category: CategoryRefused, StatusCode: resp.statusCode, ModelAnswered: true}
			case "output_text":
				text.WriteString(content.Text)
			}
		}
	}
	parsed, ok := extractJSON(text.String())
	if !ok {
		return nil, &Error{Category: CategoryUnreadable, StatusCode: resp.statusCode, ModelAnswered: true}
	}
	return &Response{
		JSON: parsed,
		Usage: Usage{
			InputTokens:      answer.Usage.InputTokens,
			OutputTokens:     answer.Usage.OutputTokens,
			CacheReadTokens:  answer.Usage.InputTokensDetails.CachedTokens,
			CacheWriteTokens: answer.Usage.InputTokensDetails.CacheWriteTokens,
		},
	}, nil
}

type openAIErrorBody struct {
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Param   string `json:"param"`
		Code    string `json:"code"`
	} `json:"error"`
}

func parseOpenAIError(resp *apiResponse) openAIErrorBody {
	var body openAIErrorBody
	_ = json.Unmarshal(resp.body, &body)
	return body
}

// No credits and every spend or usage cap: retrying doesn't help, and the admin fixes it with OpenAI.
var openAINoCreditsCodes = map[string]struct{}{
	"insufficient_quota":                {},
	"credit_balance_exhausted":          {},
	"organization_spend_limit_exceeded": {},
	"project_spend_limit_exceeded":      {},
	"api_key_spend_limit_exceeded":      {},
	"organization_usage_limit_exceeded": {},
}

func isOpenAINoCreditsCode(code string) bool {
	_, ok := openAINoCreditsCodes[code]
	return ok
}

// openAIError maps an error response to a category, from its status, code, and parameter. The message is only read
// where OpenAI gives nothing else to go on, and is never kept.
func openAIError(resp *apiResponse) error {
	body := parseOpenAIError(resp).Error
	category := CategoryUnreadable
	switch {
	case isOpenAINoCreditsCode(body.Code):
		category = CategoryNoCredits
	// A restricted key without a permission is a 401 that names the missing scope, not an invalid key.
	case resp.statusCode == http.StatusUnauthorized && strings.Contains(strings.ToLower(body.Message), "missing scopes"):
		category = CategoryNoAccess
	case resp.statusCode == http.StatusUnauthorized:
		category = CategoryInvalidKey
	// Includes a key limited to other models.
	case resp.statusCode == http.StatusForbidden:
		category = CategoryNoAccess
	case resp.statusCode == http.StatusNotFound, body.Code == "model_not_found":
		category = CategoryModelNotFound
	// A model that can't serve this kind of request, such as an embedding model.
	case resp.statusCode == http.StatusBadRequest && body.Param == "model":
		category = CategoryModelNotFound
	case resp.statusCode == http.StatusTooManyRequests:
		category = CategoryRateLimited
	case resp.statusCode >= http.StatusInternalServerError:
		category = CategoryUnreachable
	}
	return &Error{Category: category, StatusCode: resp.statusCode}
}
