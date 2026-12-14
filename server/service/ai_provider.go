package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/fleetdm/fleet/v4/server/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
)

// aiProviderCheckTimeout bounds the settings check, so a provider that never answers can't hold up PATCH /config and
// fleetctl gitops.
const aiProviderCheckTimeout = 10 * time.Second

// The reasons a settings change fails.
const (
	aiProviderReasonInvalidName   = `Choose anthropic, openai, or "" for Fleet's AI.`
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

// aiProviderUpdate is an ai_provider change in progress: the settings before and after, and the API key the caller
// sent, which never reaches the saved AppConfig.
type aiProviderUpdate struct {
	old, merged fleet.AIProviderSettings
	// inRequest is whether the request has ai_provider.  A request without it doesn't check it.
	inRequest bool
	// gitOps runs always send the key, so they never keep the stored one.
	gitOps bool
	// newKey is the API key the caller sent, when it sent one rather than leaving it out or sending the mask.
	newKey         string
	newKeyProvided bool
	// storedKey is the stored key, when it's still the provider's.  Set by validate.
	storedKey string
	// changed is whether the provider, a model, or the key changed, which is when the settings are checked and an
	// activity is created.  Set by validate.
	changed    bool
	keyChanged bool
}

// newAIProviderUpdate captures an ai_provider change from the merged config, and strips the key from it.  An empty
// provider clears the models as well as the key.
func newAIProviderUpdate(old fleet.AIProviderSettings, merged *fleet.AIProviderSettings, inRequest, gitOps bool) *aiProviderUpdate {
	// A change counts too: with ai_provider twice, the decode merges the first while the payload check sees only the
	// last, which can be null.
	changedByRequest := merged.APIKey != "" || merged.Provider != old.Provider || merged.LowModel != old.LowModel ||
		merged.HighModel != old.HighModel
	update := &aiProviderUpdate{old: old, gitOps: gitOps, inRequest: gitOps || inRequest || changedByRequest}
	update.newKey = merged.APIKey
	update.newKeyProvided = update.newKey != "" && update.newKey != fleet.MaskedPassword
	merged.APIKey = ""
	if !merged.Configured() {
		merged.LowModel, merged.HighModel = "", ""
	}
	update.merged = *merged
	return update
}

// validate checks the settings without the provider, and works out what changed.  A stored key is only kept when the
// provider stays the same: a key for one provider is useless for the other.
func (u *aiProviderUpdate) validate(ctx context.Context, svc *Service, invalid *fleet.InvalidArgumentError) error {
	merged := u.merged
	if !merged.Configured() {
		u.changed = u.old.Configured()
		return nil
	}
	if !u.inRequest {
		return nil
	}
	switch merged.Provider {
	case fleet.AIProviderAnthropic, fleet.AIProviderOpenAI:
	default:
		invalid.Append("ai_provider.provider", aiProviderReasonInvalidName)
		return nil
	}

	if merged.LowModel == "" {
		invalid.Append("ai_provider.low_model", aiProviderReasonModelRequired)
	}
	if merged.HighModel == "" {
		invalid.Append("ai_provider.high_model", aiProviderReasonModelRequired)
	}
	if u.newKeyProvided && svc.config.Server.PrivateKey == "" {
		invalid.Append("ai_provider.api_key", missingServerPrivateKeyMessage)
	}
	providerChanged := merged.Provider != u.old.Provider
	if !providerChanged && u.old.Configured() {
		stored, err := svc.aiProviderAPIKey(ctx)
		if err != nil {
			return err
		}
		u.storedKey = stored
	}
	if !u.newKeyProvided && (u.gitOps || u.storedKey == "") {
		invalid.Append("ai_provider.api_key", aiProviderReasonKeyRequired)
	}
	if invalid.HasErrors() {
		return nil
	}

	// GitOps sends the key on every run, so a key the same as the stored one is no change.
	u.keyChanged = u.newKeyProvided && u.newKey != u.storedKey
	u.changed = providerChanged || u.keyChanged || merged.LowModel != u.old.LowModel || merged.HighModel != u.old.HighModel
	return nil
}

// check checks changed settings with the provider, which doesn't spend tokens.  It runs on dry runs too, so a bad
// key fails in CI before it's applied.
func (u *aiProviderUpdate) check(ctx context.Context, svc *Service) error {
	if !u.changed || !u.merged.Configured() {
		return nil
	}
	invalid := &fleet.InvalidArgumentError{}
	key := u.newKey
	if !u.newKeyProvided {
		key = u.storedKey
	}

	client, err := svc.aiProviderClient(llm.Provider(u.merged.Provider), key)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "create AI provider client")
	}
	checkCtx, cancel := context.WithTimeout(ctx, aiProviderCheckTimeout)
	defer cancel()
	problems, err := client.CheckSettings(checkCtx, u.merged.LowModel, u.merged.HighModel)
	if err != nil {
		llmErr, ok := errors.AsType[*llm.Error](err)
		if !ok {
			return ctxerr.Wrap(ctx, err, "check AI provider settings")
		}
		switch llmErr.Category {
		case llm.CategoryNoCredits:
			// The check can't see everything that fails a generation, so credits surface there too.
			return nil
		case llm.CategoryInvalidKey:
			invalid.Append("ai_provider.api_key", aiProviderReasonInvalidKey)
		case llm.CategoryNoAccess:
			invalid.Append("ai_provider.api_key", aiProviderReasonNoAccess)
		case llm.CategoryRateLimited:
			invalid.Append("ai_provider", aiProviderReasonRateLimited)
		case llm.CategoryUnreachable:
			invalid.Append("ai_provider", aiProviderReasonUnreachable)
		default:
			invalid.Append("ai_provider", aiProviderReasonUnreadable)
		}
		return ctxerr.Wrap(ctx, invalid)
	}
	for field, model := range map[string]string{"ai_provider.low_model": u.merged.LowModel, "ai_provider.high_model": u.merged.HighModel} {
		switch problems[model] {
		case llm.CategoryModelNotFound:
			invalid.Append(field, aiProviderReasonModelNotFound)
		case llm.CategoryNotTextModel:
			invalid.Append(field, aiProviderReasonNotTextModel)
		}
	}
	if invalid.HasErrors() {
		return ctxerr.Wrap(ctx, invalid)
	}
	return nil
}

// persist stores a changed key, or soft-deletes the key when the provider is cleared.
func (u *aiProviderUpdate) persist(ctx context.Context, svc *Service) error {
	switch {
	case u.merged.Configured() && u.keyChanged:
		// Replaced without reading the old key, which can't be decrypted after a private key change.
		if err := svc.ds.ReplaceMDMConfigAssets(ctx, []fleet.MDMConfigAsset{{
			Name:  fleet.MDMAssetAIProviderAPIKey,
			Value: []byte(u.newKey),
		}}, nil); err != nil {
			return ctxerr.Wrap(ctx, err, "store AI provider API key")
		}
	case !u.merged.Configured() && u.old.Configured():
		if err := svc.ds.DeleteMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetAIProviderAPIKey}); err != nil {
			return ctxerr.Wrap(ctx, err, "delete AI provider API key")
		}
	}
	return nil
}

// newActivity records a change: of provider, or of the key or a model with the provider unchanged.
func (u *aiProviderUpdate) newActivity(ctx context.Context, svc *Service) error {
	var activity fleet.ActivityDetails
	switch {
	case u.merged.Provider != u.old.Provider:
		activity = fleet.ActivityTypeChangedAIProvider{Provider: u.merged.Name()}
	case u.changed:
		activity = fleet.ActivityTypeEditedCustomAIProvider{Provider: u.merged.Provider}
	default:
		return nil
	}
	if err := svc.NewActivity(ctx, authz.UserFromContext(ctx), activity); err != nil {
		return ctxerr.Wrapf(ctx, err, "create activity %s", activity.ActivityName())
	}
	return nil
}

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
func (svc *Service) aiProviderAPIKey(ctx context.Context) (string, error) {
	assets, err := svc.ds.GetAllMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetAIProviderAPIKey}, nil)
	if err != nil {
		if fleet.IsNotFound(err) || errors.Is(err, fleet.ErrMDMConfigAssetUndecryptable) {
			return "", nil
		}
		return "", ctxerr.Wrap(ctx, err, "get AI provider API key")
	}
	return string(assets[fleet.MDMAssetAIProviderAPIKey].Value), nil
}

// aiProviderClient is a client for the customer's AI provider.
func (svc *Service) aiProviderClient(provider llm.Provider, apiKey string) (llm.Client, error) {
	if svc.newAIProviderClient != nil {
		return svc.newAIProviderClient(provider, apiKey)
	}
	return llm.New(provider, apiKey)
}
