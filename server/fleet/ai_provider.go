package fleet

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
