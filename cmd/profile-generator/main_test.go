package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeClient answers the Apple router, the naming call, and a generation, each with a value to send as JSON, text
// for the router, or an error.
type fakeClient struct {
	mu                         sync.Mutex
	router, naming, generation any
	models                     []string
	requests                   []llm.Request
}

func (c *fakeClient) Prompt(_ context.Context, req llm.Request) (*llm.Response, error) {
	c.mu.Lock()
	c.models = append(c.models, req.Model)
	c.requests = append(c.requests, req)
	c.mu.Unlock()
	answer := c.generation
	switch {
	case req.TextAnswer:
		answer = c.router
	case strings.Contains(req.CachedSystemPrompt, "Windows CSP node a profile can set"):
		answer = map[string][]string{"areas": {"Camera"}}
	case strings.Contains(req.SystemPrompt, "Another model is writing the profile"):
		answer = c.naming
	}
	switch answer := answer.(type) {
	case error:
		return nil, answer
	case string:
		return &llm.Response{Text: answer}, nil
	}
	b, err := json.Marshal(answer)
	return &llm.Response{JSON: b}, err
}

func (c *fakeClient) CheckSettings(context.Context, ...string) (map[string]llm.Category, error) {
	return nil, nil
}

func runWith(t *testing.T, client *fakeClient, stdin string, args ...string) (map[string]any, int, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	getenv := func(name string) string {
		if name == "ANTHROPIC_API_KEY" {
			return "test-key"
		}
		return ""
	}
	newClient := func(llm.Provider, string) (llm.Client, error) { return client, nil }
	code := run(t.Context(), args, strings.NewReader(stdin), &stdout, &stderr, getenv, newClient)
	// One JSON object on stdout and nothing else, whatever went to stderr.
	var result map[string]any
	decoder := json.NewDecoder(&stdout)
	require.NoError(t, decoder.Decode(&result), stdout.String())
	assert.False(t, decoder.More(), "more than one JSON value on stdout")
	return result, code, stderr.String()
}

var settingsAnswer = map[string]any{
	"profileFilename": "camera.mobileconfig", "profileDisplayName": "Camera Disabled", "deliveryNotes": "",
	"payloads": []map[string]any{{"payloadType": "com.apple.applicationaccess", "settings": map[string]any{"allowCamera": false}}},
}

func TestGeneratedProfile(t *testing.T) {
	client := &fakeClient{router: "", generation: settingsAnswer}
	result, code, _ := runWith(t, client, `{"kind": "profile", "platform": "apple", "instructions": "Turn off the camera", "forFleet": true}`)
	assert.Equal(t, 0, code)
	assert.Equal(t, "generated", result["outcome"])
	assert.Equal(t, true, result["modelAnswered"])
	profile := result["result"].(map[string]any)
	assert.Equal(t, "mobileconfig", profile["profileType"])
	assert.Contains(t, profile["profile"], "<key>allowCamera</key>")
	assert.Equal(t, "camera.mobileconfig", profile["profileFilename"])
	assert.Equal(t, []any{map[string]any{"name": "allowCamera", "value": "false"}}, profile["items"])
	assert.Equal(t, []any{}, profile["additionalProfiles"])
	assert.Contains(t, profile, "deliveryNotes")
	// The tuned models, unless --low and --high say otherwise.
	assert.Equal(t, []string{"claude-sonnet-5-5", "claude-sonnet-5-5"}, client.models)
}

func TestNameAndDescription(t *testing.T) {
	result, code, _ := runWith(t, &fakeClient{naming: map[string]string{"name": "Disable the camera", "description": "Turns the camera off."}}, `{"kind": "nameAndDescription", "platform": "windows", "instructions": "Turn off the camera"}`)
	assert.Equal(t, 0, code)
	assert.Equal(t, map[string]any{"outcome": "generated", "result": map[string]any{"name": "Disable the camera", "description": "Turns the camera off."}, "modelAnswered": true}, result)

	result, code, _ = runWith(t, &fakeClient{naming: &llm.Error{Category: llm.CategoryRefused, ModelAnswered: true}}, `{"kind": "nameAndDescription", "platform": "apple", "instructions": "Turn off the camera"}`)
	assert.Equal(t, 0, code)
	assert.Equal(t, map[string]any{"outcome": "refused", "modelAnswered": true}, result)
}

func TestDeclinesAndFailures(t *testing.T) {
	for name, c := range map[string]struct {
		client *fakeClient
		code   int
		want   map[string]any
	}{
		"could not generate": {
			&fakeClient{router: "", generation: map[string]any{"couldNotGenerateProfile": true, "reasonWhyAProfileCouldNotBeGenerated": "No such setting."}},
			0, map[string]any{"outcome": "couldNotGenerate", "reason": "No such setting.", "modelAnswered": true},
		},
		"declined by the router": {
			&fakeClient{router: `{"settings": [{"setting": "AirDrop", "payload": "com.apple.applicationaccess/allowAirDrop"}, {"setting": "scientific mode", "declaration": "com.apple.configuration.math.settings/Calculator.ScientificMode"}]}`},
			0, map[string]any{"outcome": "couldNotGenerate", "reason": `This request needs two profiles. "scientific mode" needs the com.apple.configuration.math.settings declaration. "AirDrop" needs a.mobileconfig. Ask for each separately.`, "modelAnswered": true},
		},
		"refused": {
			&fakeClient{router: "", generation: &llm.Error{Category: llm.CategoryRefused, ModelAnswered: true}},
			0, map[string]any{"outcome": "refused", "modelAnswered": true},
		},
		"never answered": {
			&fakeClient{router: "", generation: &llm.Error{Category: llm.CategoryRateLimited, StatusCode: 429}},
			1, map[string]any{"outcome": "failed", "errorCategory": "rate_limited", "modelAnswered": false},
		},
		"a bug, after the model may have answered": {
			&fakeClient{router: "", generation: errors.New("boom")},
			1, map[string]any{"outcome": "failed", "errorCategory": "internal", "modelAnswered": true},
		},
		"answered with something unusable": {
			&fakeClient{router: "", generation: &llm.Error{Category: llm.CategoryUnreadable, ModelAnswered: true}},
			1, map[string]any{"outcome": "failed", "errorCategory": "unreadable", "modelAnswered": true},
		},
		"content of another type": {
			&fakeClient{router: "", generation: map[string]any{"configurationProfile": `{"Type": "com.apple.configuration.passcode.settings"}`, "profileFilename": "p", "settingsEnforced": []map[string]string{{"name": "a", "value": "b"}}}},
			1, map[string]any{"outcome": "failed", "errorCategory": "wrong_profile_type", "modelAnswered": true},
		},
	} {
		t.Run(name, func(t *testing.T) {
			result, code, _ := runWith(t, c.client, `{"kind": "profile", "platform": "apple", "instructions": "Turn off AirDrop and allow the calculator's scientific mode"}`)
			assert.Equal(t, c.code, code)
			assert.Equal(t, c.want, result)
		})
	}
}

func TestInvalidInput(t *testing.T) {
	for stdin, reason := range map[string]string{
		`not json`: "The request must be a JSON object.",
		`{"kind": "policy", "platform": "apple", "instructions": "x"}`:                                   `"kind" must be "profile" or "nameAndDescription".`,
		`{"kind": "profile", "platform": "linux", "instructions": "x"}`:                                  `"platform" must be one of apple windows android for profile.`,
		`{"kind": "nameAndDescription", "platform": "android", "instructions": "x"}`:                     `"platform" must be one of apple windows for nameAndDescription.`,
		`{"kind": "profile", "platform": "apple", "instructions": "  "}`:                                 `"instructions" are required.`,
		`{"kind": "profile", "platform": "apple", "instructions": "` + strings.Repeat("é", 2001) + `"}`:  "Instructions must be 2000 characters or fewer.",
		`{"kind": "profile", "platform": "apple", "instructions": "` + strings.Repeat("a", 70000) + `"}`: "The request must be 65536 bytes or fewer.",
	} {
		client := &fakeClient{}
		result, code, _ := runWith(t, client, stdin)
		assert.Equal(t, 1, code, reason)
		assert.Equal(t, map[string]any{"outcome": "invalidInput", "reason": reason}, result)
		assert.Empty(t, client.models, "the model is never asked")
	}
}

func TestModels(t *testing.T) {
	// --low and --high use the customer's models.
	client := &fakeClient{generation: map[string]any{"couldNotGenerateProfile": true}}
	_, code, _ := runWith(t, client, `{"kind": "profile", "platform": "windows", "instructions": "Turn off the camera"}`, "--low", "small", "--high", "big")
	assert.Equal(t, 0, code)
	assert.Equal(t, []string{"small", "big"}, client.models)
	assert.True(t, client.requests[0].DisableThinking, "Anthropic thinking is off where fleetdm.com turns it off")

	// --low-effort and --high-effort replace each model's effort.
	for args, want := range map[string][2]llm.Request{
		"":                                    {{Effort: llm.EffortLow, DisableThinking: true}, {Effort: llm.EffortLow, DisableThinking: true}},
		"--low-effort low":                    {{Effort: llm.EffortLow}, {Effort: llm.EffortLow, DisableThinking: true}},
		"--low-effort medium":                 {{Effort: llm.EffortMedium}, {Effort: llm.EffortLow, DisableThinking: true}},
		"--high-effort off":                   {{Effort: llm.EffortLow, DisableThinking: true}, {Effort: llm.EffortLow, DisableThinking: true}},
		"--low-effort off --high-effort high": {{Effort: llm.EffortLow, DisableThinking: true}, {Effort: llm.EffortHigh}},
		"--low-effort medium --high-effort medium": {{Effort: llm.EffortMedium}, {Effort: llm.EffortMedium}},
	} {
		client := &fakeClient{generation: map[string]any{"couldNotGenerateProfile": true}}
		var stdout, stderr bytes.Buffer
		args := append([]string{"--provider", "openai", "--low", "small", "--high", "big"}, strings.Fields(args)...)
		code := run(t.Context(), args, strings.NewReader(`{"kind": "profile", "platform": "windows", "instructions": "Turn off the camera"}`), &stdout, &stderr, func(string) string { return "k" }, func(llm.Provider, string) (llm.Client, error) { return client, nil })
		require.Equal(t, 0, code, stderr.String())
		require.Len(t, client.requests, 2, args)
		for i, req := range client.requests {
			assert.Equal(t, want[i].Effort, req.Effort, args)
			assert.Equal(t, want[i].DisableThinking, req.DisableThinking, args)
		}
	}

	// Without a key, nothing is asked, and the result says so.
	var stdout, stderr bytes.Buffer
	code = run(t.Context(), nil, strings.NewReader(`{}`), &stdout, &stderr, func(string) string { return "" }, func(llm.Provider, string) (llm.Client, error) { return &fakeClient{}, nil })
	assert.Equal(t, 1, code)
	assert.JSONEq(t, `{"outcome": "failed", "errorCategory": "invalid_key", "modelAnswered": false}`, stdout.String())
	assert.Contains(t, stderr.String(), "ANTHROPIC_API_KEY is not set")

	// Flags that don't make sense together are a usage error, with nothing on stdout.
	stdout.Reset()
	assert.Equal(t, 2, run(t.Context(), []string{"--low", "small"}, strings.NewReader(`{}`), &stdout, &stderr, func(string) string { return "k" }, nil))
	assert.Equal(t, 2, run(t.Context(), []string{"evall"}, strings.NewReader(`{}`), &stdout, &stderr, func(string) string { return "k" }, nil))
	assert.Empty(t, stdout.String())
}

// stallingClient never answers before the request's context ends.
type stallingClient struct{}

func (stallingClient) Prompt(ctx context.Context, _ llm.Request) (*llm.Response, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (stallingClient) CheckSettings(context.Context, ...string) (map[string]llm.Category, error) {
	return nil, nil
}

func TestRequestTimesOut(t *testing.T) {
	var stdout, stderr bytes.Buffer
	getenv := func(string) string { return "test-key" }
	code := run(t.Context(), []string{"--timeout", "50ms"}, strings.NewReader(`{"kind": "profile", "platform": "windows", "instructions": "Turn off the camera"}`), &stdout, &stderr, getenv, func(llm.Provider, string) (llm.Client, error) { return stallingClient{}, nil })
	assert.Equal(t, 1, code)
	assert.JSONEq(t, `{"outcome": "failed", "errorCategory": "timeout", "modelAnswered": false}`, stdout.String())
}

// A caller that never closes stdin gets the timeout response rather than a read that never ends.
func TestRequestTimesOutWhileReadingStdin(t *testing.T) {
	stdin, stdinWriter := io.Pipe()
	t.Cleanup(func() { _ = stdinWriter.Close() })
	go func() {
		_, _ = stdinWriter.Write([]byte(`{"kind": "profile", "platform": "windows", "instructions": "Turn off the camera"}`))
	}()
	var stdout, stderr bytes.Buffer
	getenv := func(string) string { return "test-key" }
	code := run(t.Context(), []string{"--timeout", "50ms"}, stdin, &stdout, &stderr, getenv, func(llm.Provider, string) (llm.Client, error) { return &fakeClient{}, nil })
	assert.Equal(t, 1, code)
	assert.JSONEq(t, `{"outcome": "failed", "errorCategory": "timeout", "modelAnswered": false}`, stdout.String())
}

func TestUsageErrors(t *testing.T) {
	getenv := func(string) string { return "test-key" }
	newClient := func(llm.Provider, string) (llm.Client, error) { return &fakeClient{}, nil }
	for name, c := range map[string]struct {
		args   []string
		stderr string
	}{
		"another provider without models":    {[]string{"--provider", "openai"}, "--provider openai needs --low and --high"},
		"an unknown provider":                {[]string{"--provider", "bedrock", "--low", "small", "--high", "big"}, `--provider must be anthropic or openai, not "bedrock"`},
		"routing only, but no Apple case":    {[]string{"eval", "--routing-only", "--platform", "windows"}, "no cases match"},
		"routing only, a case with no route": {[]string{"eval", "--routing-only", "--case", "csp-device-password"}, "no cases match"},
		"naming, but only Android":           {[]string{"eval", "--naming", "--platform", "android"}, "no cases match"},
		"routing only and naming":            {[]string{"eval", "--routing-only", "--naming"}, "each choose what an eval runs"},
		"an effort that isn't one":           {[]string{"--low", "s", "--high", "b", "--high-effort", "none"}, "an effort must be one of off, low, medium, high"},
		"an effort for the tuned models":     {[]string{"--low-effort", "low"}, "--low-effort and --high-effort need --low and --high"},
		"a negative latency budget":          {[]string{"eval", "--latency-budget", "-1s"}, "--latency-budget can't be negative"},
		"a service tier that isn't one":      {[]string{"--provider", "openai", "--low", "s", "--high", "b", "--high-service-tier", "flex"}, "a service tier must be one of default, fast, ultrafast"},
		"a service tier on Anthropic":        {[]string{"--low", "s", "--high", "b", "--low-service-tier", "fast"}, "are OpenAI's"},
		"two service tiers for one model":    {[]string{"--provider", "openai", "--low", "m", "--high", "m", "--high-service-tier", "default"}, "can't have different service tiers"},
	} {
		var stdout, stderr bytes.Buffer
		assert.Equal(t, 2, run(t.Context(), c.args, strings.NewReader(`{}`), &stdout, &stderr, getenv, newClient), name)
		assert.Contains(t, stderr.String(), c.stderr, name)
		assert.Empty(t, stdout.String(), name)
	}
	// With models, another provider is fine, and one model can name the tier it gets anyway.
	for _, args := range [][]string{
		{"--provider", "openai", "--low", "small", "--high", "big"},
		{"--provider", "openai", "--low", "m", "--high", "m", "--high-service-tier", "fast"},
	} {
		var stdout, stderr bytes.Buffer
		code := run(t.Context(), args, strings.NewReader(`{"kind": "nameAndDescription", "platform": "apple", "instructions": "x"}`), &stdout, &stderr, func(name string) string {
			if name == "OPENAI_API_KEY" {
				return "test-key"
			}
			return ""
		}, func(llm.Provider, string) (llm.Client, error) {
			return &fakeClient{naming: map[string]string{"name": "n", "description": "d"}}, nil
		})
		assert.Equal(t, 0, code, stderr.String())
	}
}

func TestEvalRequiresProviderKey(t *testing.T) {
	for key, args := range map[string][]string{
		"ANTHROPIC_API_KEY": {"eval"},
		"OPENAI_API_KEY":    {"eval", "--provider", "openai", "--low", "small", "--high", "big"},
	} {
		t.Run(key, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(t.Context(), args, strings.NewReader(""), &stdout, &stderr, func(string) string { return "" }, nil)
			assert.Equal(t, 2, code)
			assert.Empty(t, stdout.String())
			assert.Contains(t, stderr.String(), key+" is not set")
		})
	}
}

func TestEval(t *testing.T) {
	getenv := func(string) string { return "test-key" }
	evaluate := func(client *fakeClient, args ...string) (int, string) {
		var stdout, stderr bytes.Buffer
		code := run(t.Context(), append([]string{"eval", "--repeats", "1"}, args...), strings.NewReader(""), &stdout, &stderr, getenv, func(llm.Provider, string) (llm.Client, error) { return client, nil })
		return code, stdout.String()
	}

	// The customer's models get Fleet's BYO deadline, and the summary says what ran.
	_, output := evaluate(&fakeClient{generation: map[string]any{"couldNotGenerateProfile": true}}, "--case", "csp-device-password", "--provider", "openai", "--low", "small", "--high", "big", "--high-effort", "off")
	for _, want := range []string{"openai: low small (effort default, service tier fast), high big (effort off, service tier fast), latency budget 9.5s", "over the 9.5s budget", "Tokens by model:", "big: requests 1", "small: requests 1"} {
		assert.Contains(t, output, want)
	}
	// Each model's requests ask for its own service tier.
	client := &fakeClient{generation: map[string]any{"couldNotGenerateProfile": true}}
	_, output = evaluate(client, "--case", "csp-device-password", "--provider", "openai", "--low", "small", "--high", "big", "--high-service-tier", "ultrafast")
	assert.Contains(t, output, "openai: low small (effort default, service tier fast), high big (effort default, service tier ultrafast)")
	tiers := map[string]string{}
	for _, req := range client.requests {
		tiers[req.Model] = req.ServiceTier
	}
	assert.Equal(t, map[string]string{"small": "", "big": "ultrafast"}, tiers)

	_, output = evaluate(&fakeClient{generation: map[string]any{"couldNotGenerateProfile": true}}, "--case", "csp-device-password", "--latency-budget", "3s")
	assert.Contains(t, output, "fleetdm.com's tuned models, latency budget 3s")
	assert.Contains(t, output, "over the 3s budget")

	// --naming names each case rather than generating it.
	client = &fakeClient{naming: map[string]string{"name": "Password policy", "description": "Requires a password."}}
	code, output := evaluate(client, "--naming", "--case", "csp-device-password")
	assert.Equal(t, 0, code, output)
	assert.Contains(t, output, "naming windows")
	assert.Equal(t, []string{"claude-haiku-5-5"}, client.models)
}
