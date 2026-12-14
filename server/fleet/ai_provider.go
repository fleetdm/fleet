package fleet

import (
	"context"
	"errors"
)

// The AI providers a customer can use for Fleet's generative AI features in place of Fleet's own.
const (
	AIProviderAnthropic = "anthropic"
	AIProviderOpenAI    = "openai"
	// AIProviderFleet is how activities and usage statistics name Fleet's own AI, which is configured as an empty
	// provider.
	AIProviderFleet = "fleet"
)

// AIProviderSettings is the customer's own AI provider.  An empty Provider means Fleet's AI.
type AIProviderSettings struct {
	Provider string `json:"provider"`
	// APIKey is only ever written.  It is stored encrypted in mdm_config_assets and never in the AppConfig JSON, and
	// reads return it masked.
	APIKey string           `json:"api_key"`
	Models AIProviderModels `json:"models"`
}

// AIProviderModels is the model for each tier: Low for lookups, naming, and policy autofill, and High for routing and
// generation.
type AIProviderModels struct {
	Low  string `json:"low"`
	High string `json:"high"`
}

// Configured is whether a provider other than Fleet's is set.
func (s AIProviderSettings) Configured() bool {
	return s.Provider != ""
}

// Name is the provider, or AIProviderFleet for Fleet's AI.
func (s AIProviderSettings) Name() string {
	if s.Provider == "" {
		return AIProviderFleet
	}
	return s.Provider
}

// AIProviderErrorField is the error name of a failure at the customer's AI provider.
const AIProviderErrorField = "ai_provider"

// The reasons a generation with the customer's AI provider fails.  The provider's own error never reaches the
// response, since it can echo the prompt or account details.
const (
	AIProviderInvalidKeyReason    = "Your AI provider's API key isn't valid."
	AIProviderNoCreditsReason     = "Your AI provider account has no available credits."
	AIProviderUnreachableReason   = "Couldn't connect to your AI provider."
	AIProviderRateLimitedReason   = "Your AI provider is rate limiting requests."
	AIProviderModelNotFoundReason = "The model wasn't found."
)

// AutofillPolicyErrorMessage is the message of a policy autofill that failed at the customer's AI provider.
const AutofillPolicyErrorMessage = "Couldn't autofill policy"

// AIProfileGenerator generates with the customer's AI provider.  It's implemented outside the packages fleetctl
// imports, since the generator carries megabytes of schemas.
type AIProfileGenerator interface {
	// GenerateProfile fails with *AIGenerationDeclinedError when the model declines, and ErrAIGenerationUnusable when
	// it answers with something that isn't a usable profile.
	GenerateProfile(ctx context.Context, platform, instructions string) (*AIGeneratedProfile, error)
	// NameAndDescribeProfile fails with *AIGenerationDeclinedError when the model declines.
	NameAndDescribeProfile(ctx context.Context, platform, instructions string) (name, description string, err error)
	// InterpretPolicy describes what failing a policy risks and what fixing it does.
	InterpretPolicy(ctx context.Context, sql string) (risks, resolution string, err error)
}

// NewAIProfileGeneratorFunc makes a generator for the customer's AI provider.
type NewAIProfileGeneratorFunc func(settings AIProviderSettings, apiKey string) (AIProfileGenerator, error)

// AIGeneratedProfile is a profile the customer's AI provider generated.
type AIGeneratedProfile struct {
	// ProfileType is "mobileconfig", "ddm", or "csp".
	ProfileType        string
	Profile            string
	DeliveryNotes      string
	AdditionalProfiles int
}

// AIGenerationDeclinedError is the model declining a request, with its reason when it gave one.
type AIGenerationDeclinedError struct {
	Reason string
}

func (e *AIGenerationDeclinedError) Error() string {
	return "the AI declined: " + e.Reason
}

// ErrAIGenerationUnusable is an answer from the model that isn't a usable profile.
var ErrAIGenerationUnusable = errors.New("the AI's answer is not a usable profile")
