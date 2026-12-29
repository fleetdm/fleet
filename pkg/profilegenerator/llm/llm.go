// Package llm sends prompts to the AI providers a Fleet admin can configure, Anthropic and OpenAI, and gets JSON
// back. Fleet's configuration profile generator sends every model call through it, so one set of behavior and
// safety rules covers both providers.
//
// It is kept apart from the generator's prompts and schema files, which are large, so that code checking provider
// settings (and so fleetctl) can import it without them.
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
)

// Provider is an AI provider Fleet can send prompts to.
type Provider string

const (
	ProviderAnthropic Provider = "anthropic"
	ProviderOpenAI    Provider = "openai"
)

// Effort levels a request can ask for. A model that doesn't support effort, or the level asked for, answers without
// it.
const (
	EffortLow    = "low"
	EffortMedium = "medium"
	EffortHigh   = "high"
)

// Request is one prompt to a model.
type Request struct {
	Model string
	// CachedSystemPrompt is the start of the system prompt that is identical across requests. Providers cache it, so
	// it must not change from one request to the next.
	CachedSystemPrompt string
	// SystemPrompt is the rest of the system prompt, sent after the cached part.
	SystemPrompt string
	Prompt       string
	// Effort is one of the Effort constants, or empty for the model's default.
	Effort string
	// DisableThinking turns thinking off where the model allows it. OpenAI does that with reasoning effort "none",
	// or "minimal" on models without it, so there it replaces Effort unless the model rejects both.
	DisableThinking bool
	// ServiceTier is the OpenAI processing tier to ask for, or empty for DefaultOpenAIServiceTier. Anthropic ignores
	// it.
	ServiceTier string
	// MaxOutputTokens defaults to defaultMaxOutputTokens.
	MaxOutputTokens int
	// TextAnswer returns the model's answer as text, without asking for JSON, for a caller that reads the answer
	// itself.
	TextAnswer bool
	// RetryBefore, when set, allows one retry of a rate-limited or failed request if the retry can start before it.
	// Callers set it so a retry still fits in their deadline.
	RetryBefore time.Time
}

// Response is a model's answer.
type Response struct {
	// JSON is the JSON value the model answered with.
	JSON json.RawMessage
	// Text is the model's answer to a TextAnswer request.
	Text  string
	Usage Usage
	// ServiceTier is the processing tier OpenAI says served the request, which isn't always the one asked for. It's
	// empty from Anthropic.
	ServiceTier string
}

// Usage is what a request cost, in tokens.
type Usage struct {
	InputTokens      int
	OutputTokens     int
	CacheReadTokens  int
	CacheWriteTokens int
}

// Client sends prompts to one provider with one API key.
type Client interface {
	// Prompt sends a request and returns the model's JSON answer. Failures are *Error.
	Prompt(ctx context.Context, req Request) (*Response, error)
	// CheckSettings confirms the key and each model ID without spending tokens. A problem with the key or the
	// provider is returned as an *Error. Problems with individual models are returned by model ID, as
	// CategoryModelNotFound or CategoryNotTextModel.
	CheckSettings(ctx context.Context, models ...string) (map[string]Category, error)
}

// ClientFactory constructs the same client for settings checks and generation.
type ClientFactory func(provider Provider, apiKey, baseURL string) (Client, error)

// New returns a direct client for the provider. The provider's host is fixed: no setting or environment variable changes
// it, though proxy environment variables still apply. Each client has its own connections, so reuse one for the
// requests of an operation rather than making one per request.
func New(provider Provider, apiKey string) (Client, error) {
	switch provider {
	case ProviderAnthropic:
		return &anthropicClient{apiKey: apiKey, baseURL: anthropicBaseURL, httpClient: newHTTPClient()}, nil
	case ProviderOpenAI:
		return &openAIClient{apiKey: apiKey, baseURL: openAIBaseURL, httpClient: newHTTPClient()}, nil
	default:
		return nil, fmt.Errorf("unknown AI provider %q", provider)
	}
}

const (
	anthropicBaseURL = "https://api.anthropic.com"
	openAIBaseURL    = "https://api.openai.com"

	// Generated profiles are far smaller.
	maxResponseBytes = 1 << 20

	maxModelIDBytes = 256

	defaultMaxOutputTokens = 8192

	// jsonPromptSuffix is appended to every prompt that expects JSON.
	jsonPromptSuffix = `

Please do not add any text outside of the JSON or wrap it in a code fence.  Never use newline characters within double quotes.`
)

// retryDelay is a var so tests don't wait a second, and newRetryTimer so they can make the timer fire late.
var (
	retryDelay    = time.Second
	newRetryTimer = time.NewTimer
)

// Timeouts come from the caller's context, and redirects are never followed, so the key can't be sent to another
// host.  The size cap is send's rather than the client's, which drops an oversized response before its status is
// known, so a completed generation would look unanswered.
func newHTTPClient() *http.Client {
	return fleethttp.NewClient(
		fleethttp.WithNoTimeout(),
		fleethttp.WithFollowRedir(false),
	)
}

// Category is the kind of failure a request ended in.
type Category string

const (
	CategoryInvalidKey    Category = "invalid_key"
	CategoryNoAccess      Category = "no_access"
	CategoryNoCredits     Category = "no_credits"
	CategoryRateLimited   Category = "rate_limited"
	CategoryUnreachable   Category = "unreachable"
	CategoryModelNotFound Category = "model_not_found"
	// CategoryNotTextModel is only reported by CheckSettings. At generation, a model that can't generate text is
	// CategoryModelNotFound.
	CategoryNotTextModel Category = "not_text_model"
	CategoryRefused      Category = "refused"
	// CategoryUnreadable is an answer, or an error, that couldn't be used.
	CategoryUnreadable Category = "unreadable"
)

// Error is a failed request. It never carries the key, the prompt, or the provider's response body, since those can
// echo prompts or account details.
type Error struct {
	Category Category
	// StatusCode is the provider's HTTP status, or 0 when there was no response.
	StatusCode int
	// ModelAnswered is whether the model produced an answer, which a caller that gives back unanswered requests
	// needs.
	ModelAnswered bool
	// cause is only ever a context error, so callers can tell a deadline from other failures.
	cause error
}

func (e *Error) Error() string {
	if e.StatusCode != 0 {
		return fmt.Sprintf("AI provider request failed: %s (HTTP %d)", e.Category, e.StatusCode)
	}
	return fmt.Sprintf("AI provider request failed: %s", e.Category)
}

func (e *Error) Unwrap() error {
	return e.cause
}

// checkModelID rejects IDs that can't be real before they reach a URL or a request. Real IDs include dated
// snapshots and OpenAI fine-tuned IDs like "ft:gpt-6:org::id".
func checkModelID(model string) error {
	ok := model != "" && len(model) <= maxModelIDBytes && model != "." && model != ".." && utf8.ValidString(model)
	for _, r := range model {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '/' || r == '\\' {
			ok = false
			break
		}
	}
	if !ok {
		return &Error{Category: CategoryModelNotFound}
	}
	return nil
}

// apiResponse is one response from a provider, read in full.
type apiResponse struct {
	statusCode int
	body       []byte
}

// send makes one request. Transport failures, a body over the size cap, and redirects are returned as *Error.
func send(ctx context.Context, httpClient *http.Client, method, requestURL string, body any, headers map[string]string) (*apiResponse, error) {
	var bodyReader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, &Error{Category: CategoryUnreadable}
		}
		bodyReader = strings.NewReader(string(encoded))
	}
	req, err := http.NewRequestWithContext(ctx, method, requestURL, bodyReader)
	if err != nil {
		return nil, &Error{Category: CategoryUnreadable}
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, transportError(ctx, err, 0)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, transportError(ctx, err, resp.StatusCode)
	}
	if len(respBody) > maxResponseBytes {
		// Only a generation is answered by a model; a GET is a model lookup.
		return nil, &Error{Category: CategoryUnreadable, StatusCode: resp.StatusCode, ModelAnswered: method == http.MethodPost && resp.StatusCode == http.StatusOK}
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, &Error{Category: CategoryUnreachable, StatusCode: resp.StatusCode}
	}
	return &apiResponse{statusCode: resp.StatusCode, body: respBody}, nil
}

// transportError reports a failure without the underlying error, whose text includes the request URL.
func transportError(ctx context.Context, err error, statusCode int) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return &Error{Category: CategoryUnreachable, StatusCode: statusCode, cause: ctxErr}
	}
	return &Error{Category: CategoryUnreachable, StatusCode: statusCode}
}

// withRetry runs attempt, and once more if it was rate limited or failed on the provider's side and the retry can
// start before retryBefore. A rate limit or an overloaded API usually clears within a second.
func withRetry(ctx context.Context, retryBefore time.Time, attempt func() (*Response, error)) (*Response, error) {
	resp, err := attempt()
	llmErr, ok := errors.AsType[*Error](err)
	if !ok || retryBefore.IsZero() {
		return resp, err
	}
	worthRetrying := llmErr.StatusCode == http.StatusTooManyRequests || llmErr.StatusCode >= http.StatusInternalServerError
	if llmErr.Category == CategoryNoCredits || !worthRetrying || !time.Now().Add(retryDelay).Before(retryBefore) {
		return resp, err
	}
	timer := newRetryTimer(retryDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, &Error{Category: CategoryUnreachable, cause: ctx.Err()}
	case <-timer.C:
	}
	// A timer can fire late, and a retry that starts after the window would finish after the caller stopped waiting.
	if !time.Now().Before(retryBefore) {
		return resp, err
	}
	return attempt()
}

// modelURL is a provider's URL for one model, with the ID escaped.
func modelURL(baseURL, model string) string {
	return baseURL + "/v1/models/" + url.PathEscape(model)
}

// promptText is the prompt as sent, with the request for JSON unless the caller reads the answer itself.
func promptText(req Request) string {
	if req.TextAnswer {
		return req.Prompt
	}
	return req.Prompt + jsonPromptSuffix
}

// answerFrom is the response to a request whose answer is text: the text itself, or the JSON in it.
func answerFrom(req Request, text string, usage Usage, statusCode int) (*Response, error) {
	if req.TextAnswer {
		return &Response{Text: text, Usage: usage}, nil
	}
	parsed, ok := extractJSON(text)
	if !ok {
		return nil, &Error{Category: CategoryUnreadable, StatusCode: statusCode, ModelAnswered: true}
	}
	return &Response{JSON: parsed, Usage: usage}, nil
}

// extractJSON finds the JSON in a model's text answer: the whole answer, or the answer inside a code fence, or the
// last complete object when the model wrote more after its JSON.
func extractJSON(text string) (json.RawMessage, bool) {
	text = strings.TrimSpace(text)
	if fenced, ok := strings.CutPrefix(text, "```"); ok {
		text = strings.TrimPrefix(fenced, "json")
		text = strings.TrimPrefix(text, "\n")
		text = strings.TrimSuffix(text, "```")
		text = strings.TrimSuffix(text, "\n")
	}
	if json.Valid([]byte(text)) {
		return json.RawMessage(text), true
	}
	return lastJSONObject(text)
}

// lastJSONObject is the last complete JSON object in text, since a model sometimes writes a note, or a corrected
// second answer, after its JSON.
func lastJSONObject(text string) (json.RawMessage, bool) {
	var objects []string
	depth, start, inString := 0, 0, false
	for i := 0; i < len(text); i++ {
		c := text[i]
		if inString {
			switch c {
			case '\\':
				i++
			case '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			if depth == 0 {
				start = i
			}
			depth++
		case '}':
			if depth > 0 {
				depth--
				if depth == 0 {
					objects = append(objects, text[start:i+1])
				}
			}
		}
	}
	for _, object := range slices.Backward(objects) {
		if json.Valid([]byte(object)) {
			return json.RawMessage(object), true
		}
	}
	return nil, false
}
