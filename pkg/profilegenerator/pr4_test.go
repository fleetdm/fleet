package profilegenerator

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// answerClient answers every request with the same answer: a value to send as JSON, an error, or neverAnswers.
type answerClient struct {
	answer   any
	requests []llm.Request
}

var neverAnswers = struct{}{}

func (c *answerClient) Prompt(ctx context.Context, req llm.Request) (*llm.Response, error) {
	c.requests = append(c.requests, req)
	switch answer := c.answer.(type) {
	case error:
		return nil, answer
	case struct{}:
		<-ctx.Done()
		return nil, &llm.Error{Category: llm.CategoryUnreachable}
	}
	b, err := json.Marshal(c.answer)
	return &llm.Response{JSON: b}, err
}

func (c *answerClient) CheckSettings(context.Context, ...string) (map[string]llm.Category, error) {
	return nil, nil
}

func TestGenerateAndroid(t *testing.T) {
	// A declaration isn't an Android policy, and a policy is.
	result, err := testGenerator(&answerClient{answer: responseWith(`{"Type": "com.apple.configuration.passcode.settings", "Identifier": "passcode", "Payload": {"MinimumLength": 8}}`)}).Generate(t.Context(), PlatformAndroid, "Turn off the camera")
	require.NoError(t, err)
	assert.True(t, result.ContentDidNotMatchProfileType)
	client := &answerClient{answer: responseWith(`{"cameraDisabled": true}`, "Mind the deprecation.")}
	result, err = testGenerator(client).Generate(t.Context(), PlatformAndroid, "Turn off the camera")
	require.NoError(t, err)
	require.NotNil(t, result.Profile)
	assert.Equal(t, ProfileTypeAndroid, result.ProfileType)
	assert.Equal(t, `{"cameraDisabled": true}`, result.Profile.Profile)
	assert.Equal(t, "Mind the deprecation.", result.Profile.DeliveryNotes)

	// How the model is asked.
	req := client.requests[0]
	assert.Equal(t, "claude-sonnet-5-5", req.Model)
	assert.Equal(t, llm.EffortLow, req.Effort)
	assert.True(t, req.DisableThinking)
	assert.Contains(t, req.CachedSystemPrompt, "Android Management API Policy in JSON format")
	// Every $ref is expanded where it is used, without Google's "not set" enum values.
	assert.Regexp(t, `\nadvancedSecurityOverrides: \{ -- Advanced security settings\.[^\n]*\n  commonCriteriaMode: `, req.CachedSystemPrompt)
	assert.Contains(t, req.CachedSystemPrompt, "\n  developerSettings: DEVELOPER_SETTINGS_DISABLED|DEVELOPER_SETTINGS_ALLOWED -- ")
	assert.Contains(t, req.CachedSystemPrompt, "\nandroidDevicePolicyTracks: DEPRECATED [PRODUCTION|BETA] -- ")

	// A refusal is a decline, marked as a refusal.
	result, err = testGenerator(&answerClient{answer: &llm.Error{Category: llm.CategoryRefused, ModelAnswered: true}}).Generate(t.Context(), PlatformAndroid, "Turn off the camera")
	require.NoError(t, err)
	assert.True(t, result.Refused)
	assert.Nil(t, result.Profile)
}

// A regenerated schema whose refs have a cycle fails rather than expanding forever.
func TestAndroidSchemaWithARefCycle(t *testing.T) {
	_, err := renderAndroidSchema([]byte(`{"Policy": {"properties": {"a": {"$ref": "A"}}}, "A": {"properties": {"b": {"$ref": "A"}}}}`))
	require.ErrorContains(t, err, "cycle")
	rendered, err := renderAndroidSchema([]byte(`{"Policy": {"properties": {"a": {"$ref": "A", "description": "An A."}, "n": {"type": "integer", "format": "int64"}}}, "A": {"properties": {"b": {"type": "array", "items": {"type": "string"}}}}}`))
	require.NoError(t, err)
	assert.Equal(t, "a: { -- An A.\n  b: [string]\n}\nn: int64 as a quoted string", rendered)
}

func TestAndroidSystemPromptIsCachedAndTheSameForEveryRequest(t *testing.T) {
	var systemPrompts []string
	for _, instructions := range []string{"Turn off AirDrop", "Require a passcode with at least 8 characters", "Turn off the camera on BYOD phones"} {
		client := &answerClient{answer: map[string]any{"couldNotGenerateProfile": true}}
		_, err := testGenerator(client).Generate(t.Context(), PlatformAndroid, instructions)
		require.NoError(t, err)
		assert.Empty(t, client.requests[0].SystemPrompt)
		systemPrompts = append(systemPrompts, client.requests[0].CachedSystemPrompt)
	}
	assert.Len(t, slices.Compact(systemPrompts), 1, "the Android generation system prompt differs between requests")
}

func TestNameAndDescribe(t *testing.T) {
	client := &answerClient{answer: map[string]string{"name": "Disable AirDrop", "description": "Turns AirDrop off."}}
	named, err := testGenerator(client).NameAndDescribe(t.Context(), PlatformApple, "Turn off AirDrop")
	require.NoError(t, err)
	assert.Equal(t, &NameAndDescription{Name: "Disable AirDrop", Description: "Turns AirDrop off."}, named)

	// How the model is asked, for each platform.
	req := client.requests[0]
	assert.Equal(t, llm.Request{Model: "claude-haiku-5-5", Effort: llm.EffortLow, DisableThinking: true, SystemPrompt: req.SystemPrompt, Prompt: "Here are the instructions from an IT admin:\n```\nTurn off AirDrop\n```"}, req)
	assert.Contains(t, req.SystemPrompt, "Never name a key, payload type, declaration type, or file format")
	client = &answerClient{answer: map[string]string{"name": "Block USB writes", "description": "Blocks writes."}}
	_, err = testGenerator(client).NameAndDescribe(t.Context(), PlatformWindows, "Block USB writes")
	require.NoError(t, err)
	assert.Contains(t, client.requests[0].SystemPrompt, "The description may name the CSP node it sets")
	_, err = testGenerator(client).NameAndDescribe(t.Context(), PlatformAndroid, "Turn off the camera")
	require.Error(t, err)

	// A refusal is a decline rather than a failure.
	named, err = testGenerator(&answerClient{answer: &llm.Error{Category: llm.CategoryRefused, ModelAnswered: true}}).NameAndDescribe(t.Context(), PlatformApple, "Turn off AirDrop")
	require.NoError(t, err)
	assert.True(t, named.Declined)

	// A blank name or description fails, after the model answered.
	for _, blank := range []any{map[string]string{"name": "Disable AirDrop", "description": "   "}, map[string]string{"name": " ", "description": "Turns AirDrop off."}, map[string]any{"name": 5, "description": "x"}, []string{"n", "d"}} {
		_, err := testGenerator(&answerClient{answer: blank}).NameAndDescribe(t.Context(), PlatformApple, "Turn off AirDrop")
		llmErr, ok := errors.AsType[*llm.Error](err)
		require.True(t, ok, err)
		assert.True(t, llmErr.ModelAnswered)
	}

	// Cut to Fleet's limits, counted in code points, after trimming the way JavaScript trims.
	named, err = testGenerator(&answerClient{answer: map[string]string{"name": "\ufeff" + strings.Repeat("😀", 300), "description": strings.Repeat("😀", 1100) + "\u3000"}}).NameAndDescribe(t.Context(), PlatformWindows, "Block removable storage")
	require.NoError(t, err)
	assert.Equal(t, strings.Repeat("😀", 255), named.Name)
	assert.Equal(t, 1023, utf8.RuneCountInString(named.Description))

	// A lone surrogate the model escaped is one code point, as in JavaScript, so a name of 255 keeps its last letter and
	// one of 256 isn't cut inside the surrogate.
	for name, want := range map[string]string{
		strings.Repeat("a", 253) + `\ud800b`:  strings.Repeat("a", 253) + "\xed\xa0\x80b",
		strings.Repeat("a", 254) + `\ud800bc`: strings.Repeat("a", 254) + "\xed\xa0\x80",
	} {
		named, err = testGenerator(&answerClient{answer: json.RawMessage(`{"name": "` + name + `", "description": "d"}`)}).NameAndDescribe(t.Context(), PlatformWindows, "Block removable storage")
		require.NoError(t, err)
		assert.Equal(t, want, named.Name)
	}

	// Instructions that are too long are rejected without asking the model.
	client = &answerClient{answer: map[string]string{"name": "n", "description": "d"}}
	_, err = testGenerator(client).NameAndDescribe(t.Context(), PlatformApple, strings.Repeat("é", 2001))
	require.ErrorIs(t, err, ErrInstructionsTooLong)
	_, err = testGenerator(client).Generate(t.Context(), PlatformApple, strings.Repeat("é", 2001))
	require.ErrorIs(t, err, ErrInstructionsTooLong)
	assert.Empty(t, client.requests)
	_, err = testGenerator(client).NameAndDescribe(t.Context(), PlatformApple, strings.Repeat("é", 2000))
	require.NoError(t, err)
}

func TestNameAndDescribeGivesUpOnASlowModel(t *testing.T) {
	timeout := namingTimeout
	namingTimeout = 100 * time.Millisecond
	t.Cleanup(func() { namingTimeout = timeout })
	startedAt := time.Now()
	_, err := testGenerator(&answerClient{answer: neverAnswers}).NameAndDescribe(t.Context(), PlatformApple, "Turn off AirDrop")
	require.ErrorIs(t, err, ErrNamingTimedOut)
	assert.Less(t, time.Since(startedAt), time.Second)
	llmErr, ok := errors.AsType[*llm.Error](err)
	require.True(t, ok)
	assert.False(t, llmErr.ModelAnswered)
}

// A caller that waits longer than Fleet gives the router and naming proportionally longer, and never less.
func TestSetLatencyBudget(t *testing.T) {
	generator := testGenerator(&answerClient{})
	for budget, want := range map[time.Duration]time.Duration{0: 5 * time.Second, 9500 * time.Millisecond: 5 * time.Second, 10 * time.Second: 5 * time.Second, 20 * time.Second: 10 * time.Second, 15 * time.Second: 7500 * time.Millisecond} {
		generator.SetLatencyBudget(budget)
		assert.Equal(t, want, generator.deadline(5*time.Second), budget)
	}

	timeout := namingTimeout
	namingTimeout = 50 * time.Millisecond
	t.Cleanup(func() { namingTimeout = timeout })
	generator = testGenerator(&answerClient{answer: neverAnswers})
	generator.SetLatencyBudget(30 * time.Second)
	startedAt := time.Now()
	_, err := generator.NameAndDescribe(t.Context(), PlatformApple, "Turn off AirDrop")
	require.ErrorIs(t, err, ErrNamingTimedOut)
	assert.GreaterOrEqual(t, time.Since(startedAt), 150*time.Millisecond)
}

func TestInterpretPolicy(t *testing.T) {
	client := &answerClient{answer: map[string]string{"risks": "Outdated macOS.", "whatWillHappenDuringMaintenance": "We will update macOS."}}
	interpretation, err := testGenerator(client).InterpretPolicy(t.Context(), "SELECT 1 FROM os_version WHERE major >= 14;")
	require.NoError(t, err)
	assert.Equal(t, &PolicyInterpretation{Risks: "Outdated macOS.", WhatWillProbablyHappenDuringMaintenance: "We will update macOS."}, interpretation)
	req := client.requests[0]
	assert.Equal(t, "claude-haiku-4-5", req.Model)
	assert.Empty(t, req.SystemPrompt)
	assert.Contains(t, req.Prompt, "Here is the query:\n```\nSELECT 1 FROM os_version WHERE major >= 14;\n```")

	// A field left out or null is empty, as Fleet's policy autofill reads it today.
	interpretation, err = testGenerator(&answerClient{answer: map[string]any{"risks": "Outdated macOS.", "whatWillHappenDuringMaintenance": nil}}).InterpretPolicy(t.Context(), "SELECT 1;")
	require.NoError(t, err)
	assert.Equal(t, &PolicyInterpretation{Risks: "Outdated macOS."}, interpretation)

	// One that isn't text, or an answer that isn't an object, is unusable; a failed request says whether the model
	// answered.
	for _, answer := range []any{map[string]any{"risks": 1}, []string{"a"}, "text"} {
		_, err := testGenerator(&answerClient{answer: answer}).InterpretPolicy(t.Context(), "SELECT 1;")
		llmErr, ok := errors.AsType[*llm.Error](err)
		require.True(t, ok, err)
		assert.Equal(t, llm.CategoryUnreadable, llmErr.Category)
	}
	_, err = testGenerator(&answerClient{answer: &llm.Error{Category: llm.CategoryInvalidKey}}).InterpretPolicy(t.Context(), "SELECT 1;")
	llmErr, ok := errors.AsType[*llm.Error](err)
	require.True(t, ok, err)
	assert.Equal(t, llm.CategoryInvalidKey, llmErr.Category)
}

func TestBYOModels(t *testing.T) {
	models := BYOModels("low-model", "high-model")
	low := []ModelSettings{models.WindowsAreaLookup, models.NameAndDescription, models.PolicyAutofill}
	high := []ModelSettings{models.Windows, models.AppleRouter, models.Mobileconfig, models.DDM, models.Android}
	for _, settings := range low {
		assert.Equal(t, "low-model", settings.Model)
		assert.Equal(t, llm.EffortLow, settings.Effort)
	}
	for _, settings := range high {
		assert.Equal(t, "high-model", settings.Model)
		assert.Equal(t, llm.EffortLow, settings.Effort)
	}
	// Thinking is on or off as in FleetdmComModels: on only for declarations and policy autofill, which don't turn it off.
	for _, settings := range slices.Concat(low, high) {
		assert.Equal(t, settings != models.DDM && settings != models.PolicyAutofill, settings.DisableThinking, settings)
	}
	assert.Equal(t, "claude-sonnet-5-5", FleetdmComModels.Windows.Model, "the tuned models are left alone")
}

// Every kind of call belongs to exactly one of a customer's two models.
func TestModelCallsCoverEveryCall(t *testing.T) {
	var models Models
	seen := map[*ModelSettings]int{}
	for _, settings := range slices.Concat(models.LowModelCalls(), models.HighModelCalls()) {
		seen[settings]++
	}
	fields := reflect.ValueOf(&models).Elem()
	for i := range fields.NumField() {
		assert.Equal(t, 1, seen[fields.Field(i).Addr().Interface().(*ModelSettings)], fields.Type().Field(i).Name)
	}
}
