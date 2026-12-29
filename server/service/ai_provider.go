package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
)

// aiProviderCheckTimeout bounds the settings check, so a provider that never answers can't hold up PATCH /config and
// fleetctl gitops.
const aiProviderCheckTimeout = 10 * time.Second

// The reasons a settings change fails.
const (
	aiProviderReasonInvalidName   = `Choose anthropic, openai, or "" for Fleet's AI.`
	aiProviderReasonInvalidURL    = "Enter the regional HTTPS URL of Amazon Bedrock Runtime or Mantle without a path."
	aiProviderReasonKeyRequired   = "API key is required."
	aiProviderReasonModelRequired = "Model ID is required."
	aiProviderReasonModelNotFound = "Model not found. Check the model ID."
	aiProviderReasonNotTextModel  = "Not a text model. Choose a supported text model."
	aiProviderReasonInvalidKey    = "The API key isn't valid."
	aiProviderReasonNoAccess      = "The API key doesn't have access or is restricted."
	aiProviderReasonRateLimited   = "The provider is rate limiting requests."
	aiProviderReasonUnreachable   = "Couldn't connect to the provider."
	aiProviderReasonUnreadable    = "The provider returned an unexpected response."
)

// aiProviderInPayload is whether the request has ai_provider.  The decoded settings can't tell: {"high_model": ""}
// decodes to the zero value.
func aiProviderInPayload(p []byte) bool {
	var view struct {
		AIProvider json.RawMessage `json:"ai_provider"`
	}
	if err := json.Unmarshal(p, &view); err != nil {
		return false // the main decode surfaces the error
	}
	return len(view.AIProvider) > 0 && string(view.AIProvider) != "null"
}

// aiProviderAPIKey is the stored AI provider API key, or "" when none is stored or it can't be decrypted, after the
// server's private key changed.
func (svc *Service) aiProviderAPIKey(ctx context.Context, settings fleet.AIProviderSettings) (string, error) {
	assets, err := svc.ds.GetAllMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetAIProviderAPIKey}, nil)
	if err != nil {
		if fleet.IsNotFound(err) || errors.Is(err, fleet.ErrMDMConfigAssetUndecryptable) {
			return "", nil
		}
		return "", ctxerr.Wrap(ctx, err, "get AI provider API key")
	}
	value := string(assets[fleet.MDMAssetAIProviderAPIKey].Value)
	return aiProviderKeyForDestination(settings, value), nil
}

// A cached config and the encrypted asset can change at different times.
// Bind Bedrock keys to their destination so neither an old config nor a
// failed save can route a key to another host. Direct keys stay unchanged.
func aiProviderKeyForDestination(settings fleet.AIProviderSettings, value string) string {
	destination, key, bound := strings.Cut(value, "\n")
	if !bound && settings.BaseURL == "" {
		return value
	}
	if bound && settings.BaseURL != "" && destination == settings.Provider+" "+settings.BaseURL {
		return key
	}
	return ""
}

// aiProviderClient is a client for the customer's AI provider.
func (svc *Service) aiProviderClient(settings fleet.AIProviderSettings, apiKey string) (llm.Client, error) {
	factory := svc.newAIProviderClient
	if factory == nil {
		factory = llm.NewWithBaseURL
	}
	return factory(llm.Provider(settings.Provider), apiKey, settings.BaseURL)
}

// aiProfileGenerator is the generator for the customer's AI provider.  A key that's missing, or can't be decrypted
// after a private key change, fails as an invalid key.
func (svc *Service) aiProfileGenerator(ctx context.Context, settings fleet.AIProviderSettings, errMessage string) (fleet.AIProfileGenerator, error) {
	key, err := svc.aiProviderAPIKey(ctx, settings)
	if err != nil {
		return nil, err
	}
	if key == "" {
		return nil, aiProviderFailure(ctx, errMessage, fleet.AIProviderInvalidKeyReason, errors.New("no usable AI provider API key is stored"))
	}
	if svc.newAIProfileGenerator == nil {
		return nil, ctxerr.New(ctx, "generating with an AI provider isn't set up")
	}
	generator, err := svc.newAIProfileGenerator(settings, key)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "create AI profile generator")
	}
	return generator, nil
}

// generateConfigProfileWithAIProvider generates a profile with the customer's AI provider.
func (svc *Service) generateConfigProfileWithAIProvider(ctx, callCtx context.Context, settings fleet.AIProviderSettings, instructions, platform string) (*fleet.AIGeneratedProfile, error) {
	const message = fleet.AutofillConfigProfileContentErrorMessage
	generator, err := svc.aiProfileGenerator(callCtx, settings, message)
	if err != nil {
		return nil, err
	}
	generated, err := generator.GenerateProfile(callCtx, platform, instructions)
	if declined, ok := errors.AsType[*fleet.AIGenerationDeclinedError](err); ok {
		return nil, autofillDeclinedError(ctx, declined.Reason)
	}
	if err != nil {
		return nil, autofillAIProviderError(ctx, callCtx, message, err)
	}
	return generated, nil
}

// nameAndDescribeConfigProfileWithAIProvider names and describes a profile with the customer's AI provider.  A decline
// is reported as fleetdm.com's is, as the AI service being unavailable.
func (svc *Service) nameAndDescribeConfigProfileWithAIProvider(ctx, callCtx context.Context, settings fleet.AIProviderSettings, instructions, platform string) (string, string, error) {
	const message = fleet.AutofillConfigProfileNameDescriptionErrorMessage
	generator, err := svc.aiProfileGenerator(callCtx, settings, message)
	if err != nil {
		return "", "", err
	}
	name, description, err := generator.NameAndDescribeProfile(callCtx, platform, instructions)
	if declined, ok := errors.AsType[*fleet.AIGenerationDeclinedError](err); ok {
		return "", "", ctxerr.Wrap(ctx, &fleet.AutofillConfigProfileError{
			Message:     message,
			Field:       "base",
			Reason:      autofillUnavailableReason,
			InternalErr: declined,
		}, "generator declined to name the profile")
	}
	if err != nil {
		return "", "", autofillAIProviderError(ctx, callCtx, message, err)
	}
	if name == "" {
		return "", "", autofillUnreadableError(ctx, message, nil)
	}
	return name, description, nil
}

// autofillAIProviderError reports a failed profile generation with the customer's AI provider.  How the call stopped
// is checked first, since the client reports a passed deadline or a cancellation as unreachable.
func autofillAIProviderError(ctx, callCtx context.Context, message string, err error) error {
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return ctxerr.Wrap(ctx, ctx.Err(), "autofill request canceled")
	case callCtx.Err() != nil, errors.Is(err, context.DeadlineExceeded):
		return ctxerr.Wrap(ctx, &fleet.AutofillConfigProfileError{
			Message:     message,
			Field:       "base",
			Reason:      "The AI service timed out.",
			InternalErr: err,
		}, "generating with the AI provider")
	}
	if reason := aiProviderFailureReason(err); reason != "" {
		return aiProviderFailure(ctx, message, reason, err)
	}
	return autofillUnreadableError(ctx, message, err)
}

// aiProviderFailureReason is the reason for a failure at the customer's AI provider, or "" for a failure that isn't the
// provider's, such as an answer Fleet couldn't use.
func aiProviderFailureReason(err error) string {
	llmErr, ok := errors.AsType[*llm.Error](err)
	if !ok {
		return ""
	}
	switch llmErr.Category {
	case llm.CategoryInvalidKey, llm.CategoryNoAccess:
		return fleet.AIProviderInvalidKeyReason
	case llm.CategoryNoCredits:
		return fleet.AIProviderNoCreditsReason
	case llm.CategoryUnreachable:
		return fleet.AIProviderUnreachableReason
	case llm.CategoryRateLimited:
		return fleet.AIProviderRateLimitedReason
	case llm.CategoryModelNotFound:
		return fleet.AIProviderModelNotFoundReason
	}
	return ""
}

func aiProviderFailure(ctx context.Context, message, reason string, err error) error {
	return ctxerr.Wrap(ctx, &fleet.AutofillConfigProfileError{
		Message:     message,
		Field:       fleet.AIProviderErrorField,
		Reason:      reason,
		InternalErr: err,
	}, "generating with the AI provider")
}
