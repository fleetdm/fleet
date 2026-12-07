package llm

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testAPIKey = "sk-test-SECRET-KEY" //nolint:gosec // a fake key, to check it never leaks
	testPrompt = "Turn off AirDrop PROMPT-SECRET"
)

// fakeProvider records requests and answers each with the next queued response, or the last one when the queue
// runs out.
type fakeProvider struct {
	t         *testing.T
	mu        sync.Mutex
	responses []fakeResponse
	requests  []recordedRequest
}

type fakeResponse struct {
	status int
	body   string
	delay  time.Duration
	// withContentLength sends a Content-Length header even for a large body, which is otherwise chunked.
	withContentLength bool
}

type recordedRequest struct {
	method  string
	path    string
	rawPath string
	header  http.Header
	body    map[string]any
}

func newFakeProvider(t *testing.T, responses ...fakeResponse) (*fakeProvider, *httptest.Server) {
	f := &fakeProvider{t: t, responses: responses}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeProvider) serve(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	if len(raw) > 0 {
		assert.NoError(f.t, json.Unmarshal(raw, &body))
	}
	f.mu.Lock()
	f.requests = append(f.requests, recordedRequest{method: r.Method, path: r.URL.Path, rawPath: r.URL.EscapedPath(), header: r.Header.Clone(), body: body})
	resp := f.responses[0]
	if len(f.responses) > 1 {
		f.responses = f.responses[1:]
	}
	f.mu.Unlock()
	if resp.delay > 0 {
		select {
		case <-time.After(resp.delay):
		case <-r.Context().Done():
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if resp.withContentLength {
		w.Header().Set("Content-Length", strconv.Itoa(len(resp.body)))
	}
	w.WriteHeader(resp.status)
	_, _ = w.Write([]byte(resp.body))
}

func (f *fakeProvider) recorded() []recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedRequest(nil), f.requests...)
}

func (f *fakeProvider) posts() []recordedRequest {
	var posts []recordedRequest
	for _, req := range f.recorded() {
		if req.method == http.MethodPost {
			posts = append(posts, req)
		}
	}
	return posts
}

func newTestClient(provider Provider, baseURL string) Client {
	switch provider {
	case ProviderAnthropic:
		return &anthropicClient{apiKey: testAPIKey, baseURL: baseURL, httpClient: newHTTPClient()}
	default:
		return &openAIClient{apiKey: testAPIKey, baseURL: baseURL, httpClient: newHTTPClient()}
	}
}

// resetCaches forgets what earlier tests learned about models.
func resetCaches(t *testing.T) {
	t.Helper()
	forget := func() {
		anthropicModelInfos.Range(func(key, _ any) bool { anthropicModelInfos.Delete(key); return true })
		openAIReasoningSupport.Range(func(key, _ any) bool { openAIReasoningSupport.Delete(key); return true })
	}
	forget()
	t.Cleanup(forget)
}

func shortRetryDelay(t *testing.T) {
	t.Helper()
	old := retryDelay
	retryDelay = 10 * time.Millisecond
	t.Cleanup(func() { retryDelay = old })
}

// requireCategory returns the error as a value, which callers read fields from rather than handle.
func requireCategory(t *testing.T, err error, category Category) Error {
	t.Helper()
	var llmErr *Error
	require.ErrorAs(t, err, &llmErr)
	assert.Equal(t, category, llmErr.Category) // nolint:nilaway // require.ErrorAs fails the test when it's nil
	return *llmErr                             // nolint:nilaway // require.ErrorAs fails the test when it's nil
}

func TestNewFixesHosts(t *testing.T) {
	t.Setenv("ANTHROPIC_BASE_URL", "https://attacker.example.com")
	t.Setenv("OPENAI_BASE_URL", "https://attacker.example.com")

	client, err := New(ProviderAnthropic, testAPIKey)
	require.NoError(t, err)
	assert.Equal(t, "https://api.anthropic.com", client.(*anthropicClient).baseURL)

	client, err = New(ProviderOpenAI, testAPIKey)
	require.NoError(t, err)
	assert.Equal(t, "https://api.openai.com", client.(*openAIClient).baseURL)

	_, err = New("other", testAPIKey)
	require.Error(t, err)
}

// The proxy environment is read once per process, so the proxy check runs in a child process.
func TestClientUsesProxyFromEnvironment(t *testing.T) {
	if os.Getenv("LLM_PROXY_CHILD") == "1" {
		client, err := New(ProviderAnthropic, testAPIKey)
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err = client.CheckSettings(ctx, "claude-haiku-5-5")
		require.Error(t, err)
		return
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { listener.Close() })
	connects := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		line, _ := bufio.NewReader(conn).ReadString('\n')
		connects <- line
	}()

	cmd := exec.Command(os.Args[0], "-test.run=^TestClientUsesProxyFromEnvironment$") //nolint:gosec // re-runs this test binary
	cmd.Env = append(os.Environ(), "LLM_PROXY_CHILD=1", "HTTPS_PROXY=http://"+listener.Addr().String(), "NO_PROXY=", "ANTHROPIC_BASE_URL=https://attacker.example.com")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))

	select {
	case line := <-connects:
		assert.Equal(t, "CONNECT api.anthropic.com:443 HTTP/1.1\r\n", line)
	case <-time.After(5 * time.Second):
		t.Fatal("the request didn't go through the proxy")
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	resetCaches(t)
	target, targetSrv := newFakeProvider(t, fakeResponse{status: http.StatusOK, body: `{}`})
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL+r.URL.Path, http.StatusTemporaryRedirect) //nolint:gosec // a test server redirecting to another test server
	}))
	t.Cleanup(redirector.Close)

	for _, provider := range []Provider{ProviderAnthropic, ProviderOpenAI} {
		_, err := newTestClient(provider, redirector.URL).CheckSettings(t.Context(), "some-model")
		llmErr := requireCategory(t, err, CategoryUnreachable)
		assert.Equal(t, http.StatusTemporaryRedirect, llmErr.StatusCode)

		_, err = newTestClient(provider, redirector.URL).Prompt(t.Context(), Request{Model: "some-model", Prompt: testPrompt})
		llmErr = requireCategory(t, err, CategoryUnreachable)
		assert.Equal(t, http.StatusTemporaryRedirect, llmErr.StatusCode)
	}
	assert.Empty(t, target.recorded(), "the key must never reach the redirect target")
}

func TestModelIDs(t *testing.T) {
	resetCaches(t)
	for _, model := range []string{
		"", " ", "claude haiku", "claude-haiku\n", "models/gpt-6", `gpt\6`, "gpt-6\x00", "gpt-6\u0085", ".", "..",
		strings.Repeat("a", maxModelIDBytes+1), "\xff",
	} {
		fake, srv := newFakeProvider(t, fakeResponse{status: http.StatusOK, body: `{}`})
		for _, provider := range []Provider{ProviderAnthropic, ProviderOpenAI} {
			_, err := newTestClient(provider, srv.URL).Prompt(t.Context(), Request{Model: model, Prompt: testPrompt})
			requireCategory(t, err, CategoryModelNotFound)
		}
		assert.Empty(t, fake.recorded(), "model %q", model)
	}

	for _, model := range []string{
		"claude-sonnet-5-5", "claude-sonnet-5-5-20261001", "gpt-6-mini", "ft:gpt-6:my-org::abc123",
		strings.Repeat("a", maxModelIDBytes), "odd?model#id",
	} {
		require.NoError(t, checkModelID(model), model)
	}

	// IDs are escaped in a URL.
	fake, srv := newFakeProvider(t, fakeResponse{status: http.StatusOK, body: `{"id": "x"}`})
	_, err := newTestClient(ProviderOpenAI, srv.URL).CheckSettings(t.Context(), "odd?model#id")
	require.NoError(t, err)
	require.Len(t, fake.recorded(), 1)
	assert.Equal(t, "/v1/models/odd%3Fmodel%23id", fake.recorded()[0].rawPath)
	assert.Equal(t, "/v1/models/odd?model#id", fake.recorded()[0].path)
}

func TestResponsesOverTheSizeCapAreRejected(t *testing.T) {
	resetCaches(t)
	// Valid answers, so only the size makes them fail.
	pad := strings.Repeat("a", maxResponseBytes)
	huge := map[Provider]string{
		ProviderAnthropic: `{"content": [{"type": "text", "text": "{}"}], "stop_reason": "end_turn", "pad": "` + pad + `"}`,
		ProviderOpenAI:    `{"status": "completed", "output": [{"type": "message", "content": [{"type": "output_text", "text": "{}"}]}], "pad": "` + pad + `"}`,
	}
	for _, provider := range []Provider{ProviderAnthropic, ProviderOpenAI} {
		for _, withContentLength := range []bool{false, true} {
			_, srv := newFakeProvider(t, fakeResponse{status: http.StatusOK, body: huge[provider], withContentLength: withContentLength})
			_, err := newTestClient(provider, srv.URL).Prompt(t.Context(), Request{Model: "some-model", Prompt: testPrompt})
			llmErr := requireCategory(t, err, CategoryUnreadable)
			// The model did answer, so a caller that gives back unanswered requests must not give this one back.
			assert.Equal(t, http.StatusOK, llmErr.StatusCode, "%s, Content-Length %t", provider, withContentLength)
			assert.True(t, llmErr.ModelAnswered, "%s, Content-Length %t", provider, withContentLength)
		}
	}

	// A model lookup isn't a model's answer, however large.  The Anthropic check carries on past an unreadable record.
	_, srv := newFakeProvider(t, fakeResponse{status: http.StatusOK, body: `{"id": "some-model", "pad": "` + pad + `"}`, withContentLength: true})
	_, err := newTestClient(ProviderOpenAI, srv.URL).CheckSettings(t.Context(), "some-model")
	llmErr := requireCategory(t, err, CategoryUnreadable)
	assert.False(t, llmErr.ModelAnswered)
}

func TestDeadlineFromCallerContext(t *testing.T) {
	resetCaches(t)
	for _, provider := range []Provider{ProviderAnthropic, ProviderOpenAI} {
		_, srv := newFakeProvider(t, fakeResponse{status: http.StatusOK, body: `{}`, delay: 5 * time.Second})
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		_, err := newTestClient(provider, srv.URL).Prompt(ctx, Request{Model: "some-model", Prompt: testPrompt})
		cancel()
		requireCategory(t, err, CategoryUnreachable)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
	}
}

func TestRetry(t *testing.T) {
	shortRetryDelay(t)
	answer := map[Provider]string{
		ProviderAnthropic: `{"content": [{"type": "text", "text": "{\"ok\": true}"}], "stop_reason": "end_turn"}`,
		ProviderOpenAI:    `{"status": "completed", "output": [{"type": "message", "content": [{"type": "output_text", "text": "{\"ok\": true}"}]}]}`,
	}
	noCredits := map[Provider]fakeResponse{
		ProviderAnthropic: {status: http.StatusBadRequest, body: `{"type": "error", "error": {"type": "invalid_request_error", "message": "Your credit balance is too low to access the Anthropic API."}}`},
		ProviderOpenAI:    {status: http.StatusTooManyRequests, body: `{"error": {"type": "insufficient_quota", "code": "insufficient_quota", "message": "You exceeded your current quota."}}`},
	}
	modelInfo := fakeResponse{status: http.StatusOK, body: `{"id": "some-model", "lifecycle": "active"}`}

	for _, provider := range []Provider{ProviderAnthropic, ProviderOpenAI} {
		t.Run(string(provider), func(t *testing.T) {
			// The Anthropic client looks the model up first.
			withLookup := func(responses ...fakeResponse) []fakeResponse {
				if provider == ProviderAnthropic {
					return append([]fakeResponse{modelInfo}, responses...)
				}
				return responses
			}
			cases := []struct {
				name        string
				responses   []fakeResponse
				retryBefore time.Time
				wantPosts   int
				wantErr     bool
			}{
				{"rate limit is retried", withLookup(fakeResponse{status: 429, body: `{}`}, fakeResponse{status: 200, body: answer[provider]}), time.Now().Add(4 * time.Second), 2, false},
				{"server error is retried", withLookup(fakeResponse{status: 503, body: `{}`}, fakeResponse{status: 200, body: answer[provider]}), time.Now().Add(4 * time.Second), 2, false},
				{"retried only once", withLookup(fakeResponse{status: 500, body: `{}`}), time.Now().Add(4 * time.Second), 2, true},
				{"no retry without a window", withLookup(fakeResponse{status: 429, body: `{}`}, fakeResponse{status: 200, body: answer[provider]}), time.Time{}, 1, true},
				{"no retry after the window", withLookup(fakeResponse{status: 429, body: `{}`}, fakeResponse{status: 200, body: answer[provider]}), time.Now(), 1, true},
				{"no credits is never retried", withLookup(noCredits[provider], fakeResponse{status: 200, body: answer[provider]}), time.Now().Add(4 * time.Second), 1, true},
				{"a bad request is not retried", withLookup(fakeResponse{status: 400, body: `{}`}, fakeResponse{status: 200, body: answer[provider]}), time.Now().Add(4 * time.Second), 1, true},
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					resetCaches(t)
					fake, srv := newFakeProvider(t, tc.responses...)
					_, err := newTestClient(provider, srv.URL).Prompt(t.Context(), Request{Model: "some-model", Prompt: testPrompt, RetryBefore: tc.retryBefore})
					assert.Equal(t, tc.wantErr, err != nil, err)
					assert.Len(t, fake.posts(), tc.wantPosts)
				})
			}
		})
	}
}

func TestNoRetryWhenTheWaitOutlastsTheWindow(t *testing.T) {
	shortRetryDelay(t)
	old := newRetryTimer
	newRetryTimer = func(d time.Duration) *time.Timer { return time.NewTimer(d + 200*time.Millisecond) }
	t.Cleanup(func() { newRetryTimer = old })

	attempts := 0
	_, err := withRetry(t.Context(), time.Now().Add(100*time.Millisecond), func() (*Response, error) {
		attempts++
		return nil, &Error{Category: CategoryRateLimited, StatusCode: http.StatusTooManyRequests}
	})
	requireCategory(t, err, CategoryRateLimited)
	assert.Equal(t, 1, attempts)
}

// Every failure, with a provider body that echoes the key and the prompt, must not carry either.
func TestErrorsCarryNothingSensitive(t *testing.T) {
	resetCaches(t)
	echo := fmt.Sprintf(`{"type": "error", "error": {"type": "invalid_request_error", "message": "key %s prompt %s", "code": "x", "param": "y"}}`, testAPIKey, testPrompt)
	answerEcho := fmt.Sprintf(`not json %s %s`, testAPIKey, testPrompt)
	statuses := []int{400, 401, 403, 404, 429, 500, 529}
	for _, provider := range []Provider{ProviderAnthropic, ProviderOpenAI} {
		for _, status := range statuses {
			_, srv := newFakeProvider(t, fakeResponse{status: status, body: echo})
			_, err := newTestClient(provider, srv.URL).Prompt(t.Context(), Request{Model: "some-model", Prompt: testPrompt})
			require.Error(t, err)
			for _, text := range []string{err.Error(), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err)} {
				assert.NotContains(t, text, "SECRET", "%s %d", provider, status)
			}
			// A missing model is reported per model rather than as an error.
			problems, err := newTestClient(provider, srv.URL).CheckSettings(t.Context(), "some-model")
			require.True(t, err != nil || len(problems) == 1, "%s %d", provider, status)
			assert.NotContains(t, fmt.Sprintf("%#v %v", err, problems), "SECRET")
		}
		_, srv := newFakeProvider(t, fakeResponse{status: http.StatusOK, body: answerEcho})
		_, err := newTestClient(provider, srv.URL).Prompt(t.Context(), Request{Model: "some-model", Prompt: testPrompt})
		require.Error(t, err)
		assert.NotContains(t, fmt.Sprintf("%#v", err), "SECRET")

		// A transport error's text includes the URL, so it isn't kept either.
		_, err = newTestClient(provider, "http://127.0.0.1:1").Prompt(t.Context(), Request{Model: "some-model", Prompt: testPrompt})
		llmErr := requireCategory(t, err, CategoryUnreachable)
		assert.NoError(t, llmErr.cause)
	}
}

func TestExtractJSON(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{`{"a": 1}`, `{"a": 1}`, true},
		{"  {\"a\": 1}\n", `{"a": 1}`, true},
		{"```json\n{\"a\": 1}\n```", `{"a": 1}`, true},
		{"```\n{\"a\": 1}\n```", `{"a": 1}`, true},
		{"[1, 2]", "[1, 2]", true},
		{`{"a": 1} Note: I also considered {"a": 2}`, `{"a": 2}`, true},
		{`{"a": "has } brace and \" quote"} trailing`, `{"a": "has } brace and \" quote"}`, true},
		{`{"a": 1} {broken`, `{"a": 1}`, true},
		{`no json here`, "", false},
		{``, "", false},
	}
	for _, tc := range cases {
		got, ok := extractJSON(tc.in)
		assert.Equal(t, tc.ok, ok, tc.in)
		assert.Equal(t, tc.want, string(got), tc.in)
	}
}

// A caller that reads the answer itself gets the text as the model wrote it, from a prompt without the request for
// JSON.
func TestTextAnswer(t *testing.T) {
	const text = "Corrected output: {\"a\": 1}\n```"
	for _, provider := range []Provider{ProviderAnthropic, ProviderOpenAI} {
		resetCaches(t)
		answer := fakeResponse{status: http.StatusOK, body: `{"status": "completed", "output": [{"type": "message", "content": [{"type": "output_text", "text": ` + jsonString(text) + `}]}]}`}
		responses := []fakeResponse{answer}
		if provider == ProviderAnthropic {
			answer.body = `{"content": [{"type": "text", "text": ` + jsonString(text) + `}], "stop_reason": "end_turn"}`
			responses = []fakeResponse{anthropicModel(anthropicAllCapabilities), answer}
		}
		fake, srv := newFakeProvider(t, responses...)
		resp, err := newTestClient(provider, srv.URL).Prompt(t.Context(), Request{Model: "m", Prompt: testPrompt, TextAnswer: true})
		require.NoError(t, err, provider)
		assert.Equal(t, text, resp.Text, provider)
		assert.Nil(t, resp.JSON, provider)
		posts := fake.posts()
		require.Len(t, posts, 1, provider)
		prompt := posts[0].body["input"]
		if provider == ProviderAnthropic {
			prompt = posts[0].body["messages"].([]any)[0].(map[string]any)["content"]
		}
		assert.Equal(t, testPrompt, prompt, provider)
	}
}
