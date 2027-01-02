package llm

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
)

// DefaultOpenAIServiceTier is the processing tier an OpenAI request asks for when it names none.  At OpenAI's standard
// tier, its models take longer than Fleet waits for a profile.
const DefaultOpenAIServiceTier = "fast"

type openAIClient struct {
	apiKey     string
	baseURL    string
	httpClient *http.Client
	bedrock    bool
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

// openAIModelSupport caches, for the life of the process, the reasoning, caching, and service tier settings each model
// rejected, so they aren't sent again. OpenAI has no free way to ask a model what it supports.
var openAIModelSupport sync.Map // model ID -> openAIModelLimits

// openAIModelSupportWrites serializes merges, so requests that learn about one model at once all keep what they
// learned.
var openAIModelSupportWrites sync.Mutex

type openAIModelLimits struct {
	// noNone and noMinimal: the model rejects these reasoning efforts, the ways thinking is turned off or kept to
	// a minimum.
	noNone    bool
	noMinimal bool
	// noReasoning: the model rejects reasoning settings altogether.
	noReasoning bool
	// noExplicitCache: the model rejects explicit cache breakpoints, which only GPT-5.6 and later take.
	noExplicitCache bool
	// noServiceTier: the model rejected the service tier asked for, as a model Fast mode doesn't cover can.
	noServiceTier bool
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
	Model        string `json:"model"`
	Instructions string `json:"instructions,omitempty"`
	// Input is the prompt as text, or as []openAIMessage when the system prompt is sent with it.
	Input              any              `json:"input"`
	MaxOutputTokens    int              `json:"max_output_tokens"`
	PromptCacheKey     string           `json:"prompt_cache_key,omitempty"`
	PromptCacheOptions *openAICacheMode `json:"prompt_cache_options,omitempty"`
	// Always sent: OpenAI keeps responses by default.
	Store       bool             `json:"store"`
	Reasoning   *openAIReasoning `json:"reasoning,omitempty"`
	ServiceTier string           `json:"service_tier,omitempty"`
}

type openAIMessage struct {
	Type    string            `json:"type"`
	Role    string            `json:"role"`
	Content []openAIInputText `json:"content"`
}

type openAIInputText struct {
	Type            string           `json:"type"`
	Text            string           `json:"text"`
	CacheBreakpoint *openAICacheMode `json:"prompt_cache_breakpoint,omitempty"`
}

type openAICacheMode struct {
	Mode string `json:"mode"`
}

type openAIReasoning struct {
	Effort string `json:"effort"`
}

type openAIResponse struct {
	Status            string `json:"status"`
	IncompleteDetails *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Output      []openAIOutputItem `json:"output"`
	ServiceTier string             `json:"service_tier"`
	Usage       struct {
		InputTokens        int `json:"input_tokens"`
		OutputTokens       int `json:"output_tokens"`
		InputTokensDetails struct {
			CachedTokens     int `json:"cached_tokens"`
			CacheWriteTokens int `json:"cache_write_tokens"`
		} `json:"input_tokens_details"`
	} `json:"usage"`
}

type openAIOutputItem struct {
	Type   string `json:"type"`
	Role   string `json:"role"`
	Status string `json:"status"`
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
		return c.promptWithSupportedSettings(ctx, req)
	})
}

// promptWithSupportedSettings drops a reasoning, caching, or service tier setting the model rejects, and remembers that,
// so the request still gets an answer and later requests don't fail first.
func (c *openAIClient) promptWithSupportedSettings(ctx context.Context, req Request) (*Response, error) {
	cacheKey := req.Model
	if c.bedrock {
		cacheKey = c.baseURL + "/" + req.Model
	}
	for {
		var limits openAIModelLimits
		if cached, ok := openAIModelSupport.Load(cacheKey); ok {
			limits = cached.(openAIModelLimits)
		}
		if c.bedrock {
			limits.noServiceTier, limits.noExplicitCache = true, true
		}
		body := c.buildRequest(req, limits)
		if c.bedrock {
			body.PromptCacheKey = ""
		}
		resp, err := c.prompt(ctx, req, body)
		rejected, ok := errors.AsType[*openAISettingRejected](err)
		if !ok {
			return resp, err
		}
		var learned openAIModelLimits
		switch {
		case rejected.serviceTier && body.ServiceTier == "":
			return nil, rejected.err
		case rejected.serviceTier:
			learned.noServiceTier = true
		case rejected.explicitCache && body.PromptCacheOptions == nil, !rejected.explicitCache && body.Reasoning == nil:
			return nil, rejected.err
		case rejected.explicitCache:
			learned.noExplicitCache = true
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
		rememberModelLimits(cacheKey, learned)
	}
}

// rememberModelLimits adds what a request learned to what's already known about the model, rather than
// replacing it with the limits that request started from.
func rememberModelLimits(model string, learned openAIModelLimits) {
	openAIModelSupportWrites.Lock()
	defer openAIModelSupportWrites.Unlock()
	var limits openAIModelLimits
	if cached, ok := openAIModelSupport.Load(model); ok {
		limits = cached.(openAIModelLimits)
	}
	limits.noNone = limits.noNone || learned.noNone
	limits.noMinimal = limits.noMinimal || learned.noMinimal
	limits.noReasoning = limits.noReasoning || learned.noReasoning
	limits.noExplicitCache = limits.noExplicitCache || learned.noExplicitCache
	limits.noServiceTier = limits.noServiceTier || learned.noServiceTier
	openAIModelSupport.Store(model, limits)
}

func (c *openAIClient) buildRequest(req Request, limits openAIModelLimits) openAIRequest {
	maxTokens := req.MaxOutputTokens
	if maxTokens == 0 {
		maxTokens = defaultMaxOutputTokens
	}
	body := openAIRequest{
		Model:           req.Model,
		MaxOutputTokens: maxTokens,
		Store:           false,
	}
	if !limits.noServiceTier {
		body.ServiceTier = cmp.Or(req.ServiceTier, DefaultOpenAIServiceTier)
	}
	if req.CachedSystemPrompt != "" && !limits.noExplicitCache {
		// GPT-5.6 and later cache only up to a breakpoint, and top-level instructions can't hold one, so the stable part
		// is a developer message that ends in one.  Explicit mode keeps the end of each prompt, which is never reused,
		// from being written to the cache too.
		system := []openAIInputText{{Type: "input_text", Text: req.CachedSystemPrompt, CacheBreakpoint: &openAICacheMode{Mode: "explicit"}}}
		if req.SystemPrompt != "" {
			system = append(system, openAIInputText{Type: "input_text", Text: req.SystemPrompt})
		}
		body.Input = []openAIMessage{
			{Type: "message", Role: "developer", Content: system},
			{Type: "message", Role: "user", Content: []openAIInputText{{Type: "input_text", Text: promptText(req)}}},
		}
		body.PromptCacheOptions = &openAICacheMode{Mode: "explicit"}
	} else {
		// Earlier models cache the start of every prompt by themselves, so the stable part goes first and unchanged.
		var instructions []string
		for _, part := range []string{req.CachedSystemPrompt, req.SystemPrompt} {
			if part != "" {
				instructions = append(instructions, part)
			}
		}
		body.Instructions, body.Input = strings.Join(instructions, "\n\n"), promptText(req)
		// Mantle's GPT OSS route accepts but ignores top-level instructions.
		if c.bedrock && strings.HasPrefix(req.Model, "openai.gpt-oss-") && body.Instructions != "" {
			body.Input = []openAIMessage{
				{Type: "message", Role: "developer", Content: []openAIInputText{{Type: "input_text", Text: body.Instructions}}},
				{Type: "message", Role: "user", Content: []openAIInputText{{Type: "input_text", Text: promptText(req)}}},
			}
			body.Instructions = ""
		}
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

// openAISettingRejected is a request the model rejected for its reasoning, caching, or service tier settings.
type openAISettingRejected struct {
	err error
	// explicitCache: the caching settings were rejected rather than the reasoning setting.
	explicitCache        bool
	serviceTier          bool
	parameterUnsupported bool
}

func (e *openAISettingRejected) Error() string { return e.err.Error() }

func (c *openAIClient) prompt(ctx context.Context, req Request, body openAIRequest) (*Response, error) {
	resp, err := send(ctx, c.httpClient, http.MethodPost, c.baseURL+"/v1/responses", body, c.headers())
	if err != nil {
		return nil, err
	}
	if resp.statusCode != http.StatusOK {
		if apiErr := parseOpenAIError(resp).Error; resp.statusCode == http.StatusBadRequest {
			switch {
			// Explicit cache breakpoints, which models before GPT-5.6 don't take.  The message is only read when OpenAI
			// names no parameter.
			case strings.Contains(apiErr.Param, "prompt_cache") || apiErr.Param == "" && strings.Contains(apiErr.Message, "prompt_cache"):
				return nil, &openAISettingRejected{err: openAIError(resp), explicitCache: true}
			case apiErr.Param == "service_tier" || apiErr.Param == "" && strings.Contains(apiErr.Message, "service_tier"):
				return nil, &openAISettingRejected{err: openAIError(resp), serviceTier: true}
			case strings.HasPrefix(apiErr.Param, "reasoning"):
				return nil, &openAISettingRejected{err: openAIError(resp), parameterUnsupported: apiErr.Code == "unsupported_parameter"}
			}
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
	if c.bedrock && answer.Status != "completed" {
		return nil, &Error{Category: CategoryUnreadable, StatusCode: resp.statusCode, ModelAnswered: true}
	}
	// The answer's text can come in more than one part.
	var text strings.Builder
	if message := answerMessage(answer.Output); message != nil {
		if c.bedrock && (message.Role != "assistant" || message.Status != "completed") {
			return nil, &Error{Category: CategoryUnreadable, StatusCode: resp.statusCode, ModelAnswered: true}
		}
		for _, content := range message.Content {
			switch content.Type {
			case "refusal":
				return nil, &Error{Category: CategoryRefused, StatusCode: resp.statusCode, ModelAnswered: true}
			case "output_text":
				text.WriteString(content.Text)
			}
		}
	}
	if c.bedrock && text.Len() == 0 {
		return nil, &Error{Category: CategoryUnreadable, StatusCode: resp.statusCode, ModelAnswered: true}
	}
	response, err := answerFrom(req, text.String(), Usage{
		InputTokens:      answer.Usage.InputTokens,
		OutputTokens:     answer.Usage.OutputTokens,
		CacheReadTokens:  answer.Usage.InputTokensDetails.CachedTokens,
		CacheWriteTokens: answer.Usage.InputTokensDetails.CacheWriteTokens,
	}, resp.statusCode)
	if response != nil {
		response.ServiceTier = answer.ServiceTier
	}
	return response, err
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
