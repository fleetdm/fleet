package aiprofilegenerator

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeClient answers the Apple router with an empty mapping, which leaves a request a .mobileconfig, and every other
// request with answer.
type fakeClient struct {
	llm.Client
	answer any
	models []string
}

func (c *fakeClient) Prompt(_ context.Context, req llm.Request) (*llm.Response, error) {
	c.models = append(c.models, req.Model)
	if req.TextAnswer {
		return &llm.Response{}, nil
	}
	if err, ok := c.answer.(error); ok {
		return nil, err
	}
	answer, err := json.Marshal(c.answer)
	return &llm.Response{JSON: answer}, err
}

var settings = fleet.AIProviderSettings{
	Provider: fleet.AIProviderOpenAI,
	BaseURL:  "https://bedrock-runtime.us-east-1.amazonaws.com",
	LowModel: "low-model", HighModel: "high-model",
}

func newGenerator(t *testing.T, answer any) (fleet.AIProfileGenerator, *fakeClient) {
	t.Helper()
	client := &fakeClient{answer: answer}
	generator, err := New(func(provider llm.Provider, key, baseURL string) (llm.Client, error) {
		assert.Equal(t, llm.ProviderOpenAI, provider)
		assert.Equal(t, "test-key", key)
		assert.Equal(t, settings.BaseURL, baseURL)
		return client, nil
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))(settings, "test-key")
	require.NoError(t, err)
	if generator == nil {
		t.Fatal("New made no generator")
	}
	return generator, client
}

func TestGenerateProfile(t *testing.T) {
	generator, client := newGenerator(t, map[string]any{
		"profileFilename":    "Camera.mobileconfig",
		"profileDisplayName": "Camera",
		"payloads":           []any{map[string]any{"payloadType": "com.apple.applicationaccess", "settings": map[string]any{"allowCamera": false}}},
	})
	profile, err := generator.GenerateProfile(t.Context(), "apple", "Turn off the camera")
	require.NoError(t, err)
	assert.Equal(t, "mobileconfig", profile.ProfileType)
	assert.Contains(t, profile.Profile, "<key>allowCamera</key>")
	assert.Zero(t, profile.AdditionalProfiles)
	assert.Equal(t, []string{"high-model", "high-model"}, client.models, "the router and the generation use the high model")

	generator, _ = newGenerator(t, map[string]any{"couldNotGenerateProfile": true, "reasonWhyAProfileCouldNotBeGenerated": "Fleet can't do that."})
	_, err = generator.GenerateProfile(t.Context(), "apple", "Turn off the camera")
	declined, ok := errors.AsType[*fleet.AIGenerationDeclinedError](err)
	require.True(t, ok, err)
	assert.Equal(t, "Fleet can't do that.", declined.Reason)

	generator, _ = newGenerator(t, &llm.Error{Category: llm.CategoryRefused})
	_, err = generator.GenerateProfile(t.Context(), "apple", "Turn off the camera")
	declined, ok = errors.AsType[*fleet.AIGenerationDeclinedError](err)
	require.True(t, ok, err)
	assert.Empty(t, declined.Reason)

	generator, _ = newGenerator(t, &llm.Error{Category: llm.CategoryRateLimited})
	_, err = generator.GenerateProfile(t.Context(), "apple", "Turn off the camera")
	llmErr, ok := errors.AsType[*llm.Error](err)
	require.True(t, ok, err)
	assert.Equal(t, llm.CategoryRateLimited, llmErr.Category)
}

func TestNameAndDescribeProfile(t *testing.T) {
	generator, client := newGenerator(t, map[string]any{"name": "Camera", "description": "Turns off the camera."})
	name, description, err := generator.NameAndDescribeProfile(t.Context(), "windows", "Turn off the camera")
	require.NoError(t, err)
	assert.Equal(t, "Camera", name)
	assert.Equal(t, "Turns off the camera.", description)
	assert.Equal(t, []string{"low-model"}, client.models)

	generator, _ = newGenerator(t, &llm.Error{Category: llm.CategoryRefused})
	_, _, err = generator.NameAndDescribeProfile(t.Context(), "windows", "Turn off the camera")
	_, ok := errors.AsType[*fleet.AIGenerationDeclinedError](err)
	assert.True(t, ok, err)
}

func TestInterpretPolicy(t *testing.T) {
	generator, client := newGenerator(t, map[string]any{"risks": "Risky.", "whatWillHappenDuringMaintenance": "Fixed."})
	risks, resolution, err := generator.InterpretPolicy(t.Context(), "SELECT 1;")
	require.NoError(t, err)
	assert.Equal(t, "Risky.", risks)
	assert.Equal(t, "Fixed.", resolution)
	assert.Equal(t, []string{"low-model"}, client.models)
}

func TestNewClientFailure(t *testing.T) {
	_, err := New(func(llm.Provider, string, string) (llm.Client, error) {
		return nil, errors.New("no client")
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))(settings, "test-key")
	require.ErrorContains(t, err, "no client")
}
