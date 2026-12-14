package service

import (
	"context"
	"encoding/json"
	"errors"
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
