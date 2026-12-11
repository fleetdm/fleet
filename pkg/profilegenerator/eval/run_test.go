package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeClient answers the Apple router with routerReply and every generation with the next of generations, then the
// last one: a value to send as JSON, or an error.
type fakeClient struct {
	mu          sync.Mutex
	routerReply any
	generations []any
	calls       int
}

func (c *fakeClient) Prompt(_ context.Context, req llm.Request) (*llm.Response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	answer := c.routerReply
	switch {
	case req.TextAnswer:
	case strings.Contains(req.CachedSystemPrompt, "Windows CSP node a profile can set"):
		answer = map[string][]string{"areas": {"Camera"}}
	default:
		answer = c.generations[min(c.calls, len(c.generations)-1)]
		c.calls++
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

func runCases(t *testing.T, client llm.Client, cases []Case, opts Options) (Summary, string) {
	t.Helper()
	// The generator's one-time parse of its references takes seconds under the race detector.
	budget := maxElapsed
	maxElapsed = attemptTimeout
	t.Cleanup(func() { maxElapsed = budget })
	var output bytes.Buffer
	opts.Output = &output
	if opts.Repeats == 0 {
		opts.Repeats = 1
	}
	generator := profilegenerator.New(client, profilegenerator.FleetdmComModels, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return Run(t.Context(), generator, cases, opts), output.String()
}

var (
	cameraSettings = map[string]any{
		"profileFilename": "camera.mobileconfig", "deliveryNotes": "",
		"payloads": []map[string]any{{"payloadType": "com.apple.applicationaccess", "settings": map[string]any{"allowCamera": false}}},
	}
	cameraCase = Case{ID: "camera", Platform: apple, RoutesTo: mobileconfig, Instructions: "Turn off the camera",
		Expect: Expect{MustContain: []string{"<key>allowCamera</key><false/>"}}, ReadByEye: "One dict."}
	airDropMapping = `{"settings": [{"setting": "AirDrop", "payload": "com.apple.applicationaccess/allowAirDrop"}]}`
)

func TestRunTalliesEachPlatformAndTheRouter(t *testing.T) {
	windowsCase := Case{ID: "windows-camera", Platform: windows, Instructions: "Turn off the camera", Expect: Expect{MustContain: []string{"Camera/AllowCamera"}}}
	client := &fakeClient{routerReply: airDropMapping, generations: []any{
		cameraSettings, cameraSettings, cameraSettings,
		map[string]any{"profileFilename": "camera.xml", "deliveryNotes": "", "commands": []map[string]any{{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera", "data": 0}}},
	}}
	summary, output := runCases(t, client, []Case{cameraCase, windowsCase}, Options{Repeats: 3})
	assert.Equal(t, []Tally{{ProfileType: "mobileconfig", Ran: 3, Passed: 3}, {ProfileType: "csp", Ran: 3, Passed: 3}}, summary.ProfileTypes)
	assert.Equal(t, RoutingTally{Ran: 3, Correct: 3, Wrong: map[string]int{}}, summary.Routing)
	assert.True(t, summary.Passes())
	assert.Contains(t, output, "PASS apple    camera #3")
	assert.Contains(t, output, "Everything meets the 95% threshold.")
	assert.NotContains(t, output, "One dict.", "a passing result is one line unless every result is logged")

	_, output = runCases(t, &fakeClient{routerReply: airDropMapping, generations: []any{cameraSettings}}, []Case{cameraCase}, Options{LogAll: true})
	assert.Contains(t, output, "Read by eye: One dict.")
	assert.Contains(t, output, "<key>allowCamera</key>")
}

func TestRunReportsWhatWentWrong(t *testing.T) {
	// Routed elsewhere: a failed generation, and a wrong route.
	declaration := map[string]any{"configurationProfile": `{"Type": "com.apple.configuration.passcode.settings", "Identifier": "com.example.p", "Payload": {}}`, "profileFilename": "p", "settingsEnforced": []map[string]string{{"name": "a", "value": "b"}}}
	routesToADeclaration := `{"settings": [{"setting": "passcode", "declaration": "com.apple.configuration.passcode.settings/MinimumLength", "payload": "com.apple.mobiledevice.passwordpolicy/minLength"}]}`
	summary, output := runCases(t, &fakeClient{routerReply: routesToADeclaration, generations: []any{declaration}}, []Case{{
		ID: "canary", Platform: apple, RoutesTo: mobileconfig, Canary: true, Instructions: "Require a passcode", Expect: Expect{MustContain: []string{"forcePIN"}}, ReadByEye: "Look closely.",
	}}, Options{})
	assert.Equal(t, []Tally{{ProfileType: "mobileconfig", Ran: 1}}, summary.ProfileTypes)
	assert.Equal(t, RoutingTally{Ran: 1, Wrong: map[string]int{"mobileconfig -> ddm": 1}}, summary.Routing)
	assert.False(t, summary.Passes())
	for _, want := range []string{"FAIL apple    canary #1 (CANARY)", "routed to ddm rather than mobileconfig", "Read by eye: Look closely.", "Routed because: one declaration type covers every setting", `"passcode": declaration com.apple.configuration.passcode.settings/MinimumLength`, "expected mobileconfig -> ddm: 1", "Below the 95% threshold: mobileconfig, routing."} {
		assert.Contains(t, output, want)
	}

	// An expected decline must be a decline, without a link.
	declines := Case{ID: "decline", Platform: windows, Instructions: "Restart the device", Expect: Expect{ExpectFailure: true}}
	for answer, want := range map[string]string{
		`{"couldNotGenerateProfile": true, "reasonWhyAProfileCouldNotBeGenerated": "Use a script."}`:                                                                         "",
		`{"couldNotGenerateProfile": true, "reasonWhyAProfileCouldNotBeGenerated": "See ftp://x.example."}`:                                                                  "",
		`{"profileFilename": "p.xml", "deliveryNotes": "", "commands": [{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera", "data": 0}]}`: "expected this request to be refused, but a profile was generated",
		`{"configurationProfile": "{\"a\": 1}", "profileFilename": "p", "settingsEnforced": [{"name": "a", "value": "b"}]}`:                                                  "expected this request to be refused, but it generated content that isn't a csp profile",
	} {
		_, output := runCases(t, &fakeClient{generations: []any{json.RawMessage(answer)}}, []Case{declines}, Options{})
		if want == "" {
			assert.Contains(t, output, "PASS windows  decline #1", answer)
		} else {
			assert.Contains(t, output, want, answer)
		}
	}
	// A link survives in a reason only when the generator didn't recognize it, which the check still catches.
	assert.Equal(t, []string{`reason contains a link: "see www.example.com"`}, CheckDeclineReason("see www.example.com", Expect{}))
}

func TestRunRetriesWhatTheAPICouldNotServe(t *testing.T) {
	pause := retryPause
	retryPause = 0
	t.Cleanup(func() { retryPause = pause })
	client := &fakeClient{routerReply: airDropMapping, generations: []any{&llm.Error{Category: llm.CategoryRateLimited, StatusCode: 429}, cameraSettings}}
	summary, _ := runCases(t, client, []Case{cameraCase}, Options{})
	assert.True(t, summary.Passes())
	// But only once, and not a request that was wrong.
	for _, generations := range [][]any{
		{&llm.Error{Category: llm.CategoryRateLimited, StatusCode: 429}, &llm.Error{Category: llm.CategoryRateLimited, StatusCode: 429}, cameraSettings},
		{&llm.Error{Category: llm.CategoryNoCredits, StatusCode: 400}, cameraSettings},
	} {
		err := generations[0]
		client := &fakeClient{routerReply: airDropMapping, generations: generations}
		summary, output := runCases(t, client, []Case{cameraCase}, Options{})
		assert.False(t, summary.Passes(), err)
		assert.Contains(t, output, "unexpected error: generating a mobileconfig profile: AI provider request failed", err)
	}
}

func TestRunRoutingOnly(t *testing.T) {
	cases := []Case{cameraCase, {ID: "no-route", Platform: apple, Instructions: "x", Expect: Expect{ExpectFailure: true}}, {ID: "windows", Platform: windows, Instructions: "x"}}
	client := &fakeClient{routerReply: airDropMapping}
	summary, output := runCases(t, client, cases, Options{RoutingOnly: true, Repeats: 2})
	assert.Empty(t, summary.ProfileTypes)
	assert.Equal(t, RoutingTally{Ran: 2, Correct: 2, Wrong: map[string]int{}}, summary.Routing)
	assert.True(t, summary.Passes())
	assert.Zero(t, client.calls, "nothing is generated")
	assert.NotContains(t, output, "no-route")

	// A router call that fails outright fails the run.
	summary, _ = runCases(t, &fakeClient{}, []Case{{ID: "too-long", Platform: apple, RoutesTo: ddm, Instructions: strings.Repeat("é", 2001)}}, Options{RoutingOnly: true})
	assert.Equal(t, 1, summary.Errors)
	assert.False(t, summary.Passes())
}

// Each Apple case is tallied under the profile type it should be routed to, so a .mobileconfig's passes can't hide a
// declaration's failures.
func TestRunTalliesAppleCasesByProfileType(t *testing.T) {
	declaration := map[string]any{"configurationProfile": `{"Type": "com.apple.configuration.passcode.settings", "Identifier": "com.example.p", "Payload": {"MinimumLength": 8}}`, "profileFilename": "p", "settingsEnforced": []map[string]string{{"name": "a", "value": "b"}}}
	routesToADeclaration := `{"settings": [{"setting": "passcode", "declaration": "com.apple.configuration.passcode.settings/MinimumLength", "payload": "com.apple.mobiledevice.passwordpolicy/minLength"}]}`
	passcode := Case{ID: "passcode", Platform: apple, RoutesTo: ddm, Instructions: "Require a passcode", Expect: Expect{MustContain: []string{"MinimumLength"}}}
	refused := Case{ID: "refused", Platform: apple, Instructions: "Restart the Mac", Expect: Expect{ExpectFailure: true}}
	summary, _ := runCases(t, &fakeClient{routerReply: routesToADeclaration, generations: []any{declaration}}, []Case{passcode}, Options{})
	assert.Equal(t, []Tally{{ProfileType: "ddm", Ran: 1, Passed: 1}}, summary.ProfileTypes)
	summary, _ = runCases(t, &fakeClient{routerReply: "", generations: []any{map[string]any{"couldNotGenerateProfile": true}}}, []Case{refused}, Options{})
	assert.Equal(t, []Tally{{ProfileType: "apple declines", Ran: 1, Passed: 1}}, summary.ProfileTypes)
}

// A stalled generation is given up on rather than holding up the cases after it.
func TestRunGivesUpOnAStalledGeneration(t *testing.T) {
	timeout := attemptTimeout
	attemptTimeout = 50 * time.Millisecond
	t.Cleanup(func() { attemptTimeout = timeout })
	summary, output := runCases(t, &stallingClient{}, []Case{{ID: "stalls", Platform: windows, Instructions: "Turn off the camera"}}, Options{})
	assert.False(t, summary.Passes())
	assert.Contains(t, output, "unexpected error: gave up after 50ms")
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

func TestAssessChecksLatency(t *testing.T) {
	result := &profilegenerator.Result{ProfileType: csp, Profile: &profilegenerator.GeneratedProfile{Profile: "<Replace/>"}, Timings: profilegenerator.Timings{Configuration: time.Second, Generation: 10 * time.Second}}
	failures, _ := assess(Case{Platform: windows}, outcome{result: result, elapsed: 11 * time.Second}, false)
	assert.Equal(t, []string{"took 11s (routing 0s, lookups 1s, generation 10s), over the 10s budget"}, failures)
	// Declines too, since Fleet waits no longer for one.
	failures, _ = assess(Case{Platform: windows, Expect: Expect{ExpectFailure: true}}, outcome{result: &profilegenerator.Result{ProfileType: csp}, elapsed: 11 * time.Second}, false)
	assert.Len(t, failures, 1)
	failures, _ = assess(Case{Platform: windows}, outcome{result: result, elapsed: 10 * time.Second}, false)
	assert.Empty(t, failures)
}

// The generator strips links from a reason, so a decline only fails this way if it stops doing that.
func TestAssessChecksDeclineReasons(t *testing.T) {
	declines := Case{Platform: windows, Expect: Expect{ExpectFailure: true}}
	failures, _ := assess(declines, outcome{result: &profilegenerator.Result{ProfileType: csp, Reason: "See https://example.com."}}, false)
	assert.Equal(t, []string{`reason contains a link: "See https://example.com."`}, failures)
	failures, _ = assess(declines, outcome{result: &profilegenerator.Result{ProfileType: csp, Reason: "Use a script."}}, false)
	assert.Empty(t, failures)
}

func TestPasses(t *testing.T) {
	for name, c := range map[string]struct {
		summary Summary
		passes  bool
	}{
		"exactly 95%":          {Summary{ProfileTypes: []Tally{{Ran: 20, Passed: 19}}}, true},
		"below 95%":            {Summary{ProfileTypes: []Tally{{Ran: 20, Passed: 18}}}, false},
		"one type below 95%":   {Summary{ProfileTypes: []Tally{{Ran: 100, Passed: 100}, {Ran: 20, Passed: 16}}}, false},
		"routing below 95%":    {Summary{ProfileTypes: []Tally{{Ran: 1, Passed: 1}}, Routing: RoutingTally{Ran: 20, Correct: 18}}, false},
		"an untallied failure": {Summary{Errors: 1, Routing: RoutingTally{Ran: 1, Correct: 1}}, false},
		"nothing ran":          {Summary{}, false},
	} {
		assert.Equal(t, c.passes, c.summary.Passes(), name)
	}
}

func TestWithADMXTemplatesCollapsed(t *testing.T) {
	profile := "<Data><![CDATA[<?xml version=\"1.0\"?><policyDefinitions>" + strings.Repeat("x", 4000) + "</policyDefinitions>]]></Data>"
	require.Equal(t, "<Data><![CDATA[…ADMX template, 4 KB…]]></Data>", withADMXTemplatesCollapsed(profile))
	assert.Equal(t, "<Data><![CDATA[text]]></Data>", withADMXTemplatesCollapsed("<Data><![CDATA[text]]></Data>"))
}
