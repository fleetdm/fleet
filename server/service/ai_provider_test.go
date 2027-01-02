package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

// fakeAIProviderClient stands in for the customer's AI provider.
type fakeAIProviderClient struct {
	llm.Client
	err      error
	problems map[string]llm.Category

	checked  bool
	models   []string
	deadline time.Duration
}

func (c *fakeAIProviderClient) CheckSettings(ctx context.Context, models ...string) (map[string]llm.Category, error) {
	c.checked = true
	c.models = models
	if deadline, ok := ctx.Deadline(); ok {
		c.deadline = time.Until(deadline)
	}
	return c.problems, c.err
}

func TestAIProviderKeyForDestination(t *testing.T) {
	const endpoint = "https://bedrock-runtime.us-east-1.amazonaws.com"
	const bound = "openai " + endpoint + "\nkey"
	bedrock := fleet.AIProviderSettings{Provider: "openai", BaseURL: endpoint}
	direct := fleet.AIProviderSettings{Provider: "openai"}
	require.Equal(t, "key", aiProviderKeyForDestination(direct, "key"))
	require.Equal(t, "key", aiProviderKeyForDestination(bedrock, bound))
	require.Empty(t, aiProviderKeyForDestination(direct, bound))
	require.Empty(t, aiProviderKeyForDestination(bedrock, "key"))
	bedrock.Provider = "anthropic"
	require.Empty(t, aiProviderKeyForDestination(bedrock, bound))
	bedrock.Provider = "openai"
	bedrock.BaseURL = "https://bedrock-runtime.us-west-2.amazonaws.com"
	require.Empty(t, aiProviderKeyForDestination(bedrock, bound))
}

func TestVerifyChangedAIProviderRejectsInvalidDestination(t *testing.T) {
	// Even without a test factory, a bad origin must fail before the metadata lookup.
	svc := &Service{}
	settings := fleet.AIProviderSettings{Provider: fleet.AIProviderAnthropic, BaseURL: "https://example.com"}
	err := svc.verifyChangedAIProvider(t.Context(), settings, true, "test-key")
	require.ErrorContains(t, err, "invalid AI provider base URL")
}

func TestModifyAppConfigAIProvider(t *testing.T) {
	const (
		storedKey = "stored-key" //nolint:gosec // G101: test value, not a real credential
		newKey    = "new-key"    //nolint:gosec // G101: test value, not a real credential
	)
	anthropic := fleet.AIProviderSettings{
		Provider: fleet.AIProviderAnthropic,
		LowModel: "claude-low", HighModel: "claude-high",
	}
	const baseURL = "https://bedrock-runtime.us-east-1.amazonaws.com"
	bedrock := anthropic
	bedrock.BaseURL = baseURL
	errUndecryptable := fmt.Errorf("decrypting: %w", fleet.ErrMDMConfigAssetUndecryptable)

	type storedState struct {
		settings fleet.AIProviderSettings
		// keyErr is returned when the key is read: a missing or undecryptable key, or a datastore failure.
		keyErr error
	}
	type want struct {
		// errs are the expected 422 reasons by field.  Empty means the save succeeds.
		errs map[string]string
		// errContains is a non-422 failure.
		errContains string
		// checkedKey is the key the provider check is expected to use.  Empty means no check.
		checkedKey  string
		checkedURL  string
		insertedKey string
		deleted     bool
		activity    activity_api.ActivityDetails
		saved       *fleet.AIProviderSettings
	}

	cases := []struct {
		name       string
		stored     storedState
		body       string
		gitOps     bool
		dryRun     bool
		checkErr   error
		problems   map[string]llm.Category
		aiDisabled bool
		want       want
	}{
		{
			name: "Bedrock URL is checked and saved with its own key",
			body: fmt.Sprintf(`{"ai_provider":{"provider":"anthropic","base_url":"%s/","api_key":%q,"low_model":"claude-low","high_model":"claude-high"}}`, baseURL, newKey),
			want: want{checkedKey: newKey, checkedURL: baseURL, insertedKey: "anthropic " + baseURL + "\n" + newKey, activity: fleet.ActivityTypeChangedAIProvider{Provider: "anthropic"}, saved: &bedrock},
		},
		{
			name:   "a second trailing slash is rejected before URL normalization",
			stored: storedState{settings: anthropic},
			body:   fmt.Sprintf(`{"ai_provider":{"base_url":"%s//","api_key":%q}}`, baseURL, newKey),
			want:   want{errs: map[string]string{"ai_provider.base_url": aiProviderReasonInvalidURL}},
		},
		{
			name:   "switching hosts cannot reuse a masked provider key",
			stored: storedState{settings: anthropic},
			body:   fmt.Sprintf(`{"ai_provider":{"base_url":"%s","api_key":%q}}`, baseURL, fleet.MaskedPassword),
			want:   want{errs: map[string]string{"ai_provider.api_key": aiProviderReasonKeyRequired}},
		},
		{
			name:   "removing a Bedrock URL requires a new key",
			stored: storedState{settings: bedrock},
			body:   `{"ai_provider":{"base_url":""}}`,
			want:   want{errs: map[string]string{"ai_provider.api_key": aiProviderReasonKeyRequired}},
		},
		{
			name:   "a model change keeps the Bedrock key on its host",
			stored: storedState{settings: bedrock},
			body:   `{"ai_provider":{"high_model":"claude-new"}}`,
			want: want{checkedKey: storedKey, checkedURL: baseURL, activity: fleet.ActivityTypeEditedCustomAIProvider{Provider: "anthropic"},
				saved: &fleet.AIProviderSettings{Provider: "anthropic", BaseURL: baseURL, LowModel: "claude-low", HighModel: "claude-new"}},
		},
		{
			name:   "rejects another origin before checking the key on a dry run",
			stored: storedState{settings: anthropic},
			body:   fmt.Sprintf(`{"ai_provider":{"base_url":"https://bedrock-runtime.us-east-1.amazonaws.com.example.com","api_key":%q}}`, newKey),
			dryRun: true,
			want:   want{errs: map[string]string{"ai_provider.base_url": aiProviderReasonInvalidURL}},
		},
		{
			name:   "clearing the provider also drops its base URL",
			stored: storedState{settings: bedrock},
			body:   `{"ai_provider":{"provider":""}}`,
			want:   want{deleted: true, activity: fleet.ActivityTypeChangedAIProvider{Provider: "fleet"}, saved: &fleet.AIProviderSettings{}},
		},
		{
			name: "configure saves the key encrypted and checks it",
			body: fmt.Sprintf(`{"ai_provider":{"provider":"anthropic","api_key":%q,"low_model":"claude-low","high_model":"claude-high"}}`, newKey),
			want: want{checkedKey: newKey, insertedKey: newKey, activity: fleet.ActivityTypeChangedAIProvider{Provider: "anthropic"}, saved: &anthropic},
		},
		{
			name:       "configure with generative AI turned off",
			aiDisabled: true,
			body:       fmt.Sprintf(`{"ai_provider":{"provider":"anthropic","api_key":%q,"low_model":"claude-low","high_model":"claude-high"}}`, newKey),
			want:       want{checkedKey: newKey, insertedKey: newKey, activity: fleet.ActivityTypeChangedAIProvider{Provider: "anthropic"}, saved: &anthropic},
		},
		{
			name: "unknown provider",
			body: fmt.Sprintf(`{"ai_provider":{"provider":"gemini","api_key":%q,"low_model":"a","high_model":"b"}}`, newKey),
			want: want{errs: map[string]string{"ai_provider.provider": aiProviderReasonInvalidName}},
		},
		{
			name: "missing models",
			body: fmt.Sprintf(`{"ai_provider":{"provider":"openai","api_key":%q}}`, newKey),
			want: want{errs: map[string]string{
				"ai_provider.low_model":  aiProviderReasonModelRequired,
				"ai_provider.high_model": aiProviderReasonModelRequired,
			}},
		},
		{
			name:   "missing key with none stored",
			stored: storedState{keyErr: newNotFoundError()},
			body:   `{"ai_provider":{"provider":"anthropic","low_model":"claude-low","high_model":"claude-high"}}`,
			want:   want{errs: map[string]string{"ai_provider.api_key": aiProviderReasonKeyRequired}},
		},
		{
			name:   "masked key with none stored",
			stored: storedState{keyErr: newNotFoundError()},
			body:   fmt.Sprintf(`{"ai_provider":{"provider":"anthropic","api_key":%q,"low_model":"claude-low","high_model":"claude-high"}}`, fleet.MaskedPassword),
			want:   want{errs: map[string]string{"ai_provider.api_key": aiProviderReasonKeyRequired}},
		},
		{
			name:   "masked key with a changed provider",
			stored: storedState{settings: anthropic},
			body:   fmt.Sprintf(`{"ai_provider":{"provider":"openai","api_key":%q,"low_model":"gpt-low","high_model":"gpt-high"}}`, fleet.MaskedPassword),
			want:   want{errs: map[string]string{"ai_provider.api_key": aiProviderReasonKeyRequired}},
		},
		{
			name:   "gitops run without a key",
			stored: storedState{settings: anthropic},
			gitOps: true,
			body:   `{"ai_provider":{"provider":"anthropic","api_key":"","low_model":"claude-low","high_model":"claude-high"}}`,
			want:   want{errs: map[string]string{"ai_provider.api_key": aiProviderReasonKeyRequired}},
		},
		{
			name:   "one model keeps the stored key",
			stored: storedState{settings: anthropic},
			body:   `{"ai_provider":{"high_model":"claude-higher"}}`,
			want: want{
				checkedKey: storedKey,
				activity:   fleet.ActivityTypeEditedCustomAIProvider{Provider: "anthropic"},
				saved:      &fleet.AIProviderSettings{Provider: "anthropic", LowModel: "claude-low", HighModel: "claude-higher"},
			},
		},
		{
			name:   "emptied model",
			stored: storedState{settings: anthropic},
			body:   `{"ai_provider":{"high_model":""}}`,
			want:   want{errs: map[string]string{"ai_provider.high_model": aiProviderReasonModelRequired}},
		},
		{
			name:   "null ai_provider",
			stored: storedState{settings: anthropic, keyErr: errUndecryptable},
			body:   `{"ai_provider":null}`,
			want:   want{saved: &anthropic},
		},
		{
			name:   "a trailing null ai_provider doesn't hide an invalid one",
			stored: storedState{settings: anthropic},
			body:   fmt.Sprintf(`{"ai_provider":{"provider":"gemini","api_key":%q,"low_model":"a","high_model":"b"},"ai_provider":null}`, newKey),
			want:   want{errs: map[string]string{"ai_provider.provider": aiProviderReasonInvalidName}},
		},
		{
			name:   "a trailing null ai_provider doesn't hide a model change",
			stored: storedState{settings: anthropic},
			body:   `{"ai_provider":{"high_model":"claude-higher"},"ai_provider":null}`,
			want: want{
				checkedKey: storedKey,
				activity:   fleet.ActivityTypeEditedCustomAIProvider{Provider: "anthropic"},
				saved:      &fleet.AIProviderSettings{Provider: "anthropic", LowModel: "claude-low", HighModel: "claude-higher"},
			},
		},
		{
			name:   "new key with the same provider",
			stored: storedState{settings: anthropic},
			body:   fmt.Sprintf(`{"ai_provider":{"api_key":%q}}`, newKey),
			want:   want{checkedKey: newKey, insertedKey: newKey, activity: fleet.ActivityTypeEditedCustomAIProvider{Provider: "anthropic"}, saved: &anthropic},
		},
		{
			name:   "resending the stored key is no change",
			stored: storedState{settings: anthropic},
			body:   fmt.Sprintf(`{"ai_provider":{"provider":"anthropic","api_key":%q,"low_model":"claude-low","high_model":"claude-high"}}`, storedKey),
			want:   want{saved: &anthropic},
		},
		{
			name:   "unchanged gitops run",
			stored: storedState{settings: anthropic},
			gitOps: true,
			body:   fmt.Sprintf(`{"ai_provider":{"provider":"anthropic","api_key":%q,"low_model":"claude-low","high_model":"claude-high"}}`, storedKey),
			want:   want{saved: &anthropic},
		},
		{
			name:   "request without ai_provider",
			stored: storedState{settings: anthropic, keyErr: errUndecryptable},
			body:   `{"org_info":{"org_name":"Other"}}`,
			want:   want{saved: &anthropic},
		},
		{
			name:   "undecryptable stored key needs a new one",
			stored: storedState{settings: anthropic, keyErr: errUndecryptable},
			body:   `{"ai_provider":{"high_model":"claude-higher"}}`,
			want:   want{errs: map[string]string{"ai_provider.api_key": aiProviderReasonKeyRequired}},
		},
		{
			name:   "undecryptable stored key replaced",
			stored: storedState{settings: anthropic, keyErr: errUndecryptable},
			body:   fmt.Sprintf(`{"ai_provider":{"api_key":%q}}`, newKey),
			want:   want{checkedKey: newKey, insertedKey: newKey, activity: fleet.ActivityTypeEditedCustomAIProvider{Provider: "anthropic"}, saved: &anthropic},
		},
		{
			name:   "stored key read failure",
			stored: storedState{settings: anthropic, keyErr: errors.New("connection refused")},
			body:   `{"ai_provider":{"high_model":"claude-higher"}}`,
			want:   want{errContains: "connection refused"},
		},
		{
			name:   "empty provider clears the key and models",
			stored: storedState{settings: anthropic},
			body:   `{"ai_provider":{"provider":""}}`,
			want:   want{deleted: true, activity: fleet.ActivityTypeChangedAIProvider{Provider: "fleet"}, saved: &fleet.AIProviderSettings{}},
		},
		{
			name:   "gitops run without ai_provider clears it",
			stored: storedState{settings: anthropic},
			gitOps: true,
			body:   `{}`,
			want:   want{deleted: true, activity: fleet.ActivityTypeChangedAIProvider{Provider: "fleet"}, saved: &fleet.AIProviderSettings{}},
		},
		{
			name:   "gitops run without ai_provider and none configured",
			gitOps: true,
			body:   `{}`,
			want:   want{saved: &fleet.AIProviderSettings{}},
		},
		{
			name:     "dry run with a bad key",
			dryRun:   true,
			gitOps:   true,
			body:     fmt.Sprintf(`{"ai_provider":{"provider":"anthropic","api_key":%q,"low_model":"claude-low","high_model":"claude-high"}}`, newKey),
			checkErr: &llm.Error{Category: llm.CategoryInvalidKey},
			want:     want{checkedKey: newKey, errs: map[string]string{"ai_provider.api_key": aiProviderReasonInvalidKey}},
		},
		{
			name:   "dry run with a good key",
			dryRun: true,
			gitOps: true,
			body:   fmt.Sprintf(`{"ai_provider":{"provider":"anthropic","api_key":%q,"low_model":"claude-low","high_model":"claude-high"}}`, newKey),
			want:   want{checkedKey: newKey},
		},
		{
			name:     "no credits still saves",
			body:     fmt.Sprintf(`{"ai_provider":{"provider":"anthropic","api_key":%q,"low_model":"claude-low","high_model":"claude-high"}}`, newKey),
			checkErr: &llm.Error{Category: llm.CategoryNoCredits},
			want:     want{checkedKey: newKey, insertedKey: newKey, activity: fleet.ActivityTypeChangedAIProvider{Provider: "anthropic"}, saved: &anthropic},
		},
		{
			name:     "models the provider doesn't have, or that can't generate text",
			body:     fmt.Sprintf(`{"ai_provider":{"provider":"anthropic","api_key":%q,"low_model":"claude-low","high_model":"claude-high"}}`, newKey),
			problems: map[string]llm.Category{"claude-low": llm.CategoryModelNotFound, "claude-high": llm.CategoryNotTextModel},
			want: want{checkedKey: newKey, errs: map[string]string{
				"ai_provider.low_model":  aiProviderReasonModelNotFound,
				"ai_provider.high_model": aiProviderReasonNotTextModel,
			}},
		},
	}
	for category, wantErr := range map[llm.Category][2]string{
		llm.CategoryInvalidKey:  {"ai_provider.api_key", aiProviderReasonInvalidKey},
		llm.CategoryNoAccess:    {"ai_provider.api_key", aiProviderReasonNoAccess},
		llm.CategoryRateLimited: {"ai_provider", aiProviderReasonRateLimited},
		llm.CategoryUnreachable: {"ai_provider", aiProviderReasonUnreachable},
		llm.CategoryUnreadable:  {"ai_provider", aiProviderReasonUnreadable},
	} {
		cases = append(cases, struct {
			name       string
			stored     storedState
			body       string
			gitOps     bool
			dryRun     bool
			checkErr   error
			problems   map[string]llm.Category
			aiDisabled bool
			want       want
		}{
			name:     "check fails with " + string(category),
			body:     fmt.Sprintf(`{"ai_provider":{"provider":"openai","api_key":%q,"low_model":"gpt-low","high_model":"gpt-high"}}`, newKey),
			checkErr: &llm.Error{Category: category},
			want:     want{checkedKey: newKey, errs: map[string]string{wantErr[0]: wantErr[1]}},
		})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			cfg := config.TestConfig()
			cfg.Server.PrivateKey = "test-private-key-not-used-by-mock"
			client := &fakeAIProviderClient{err: tc.checkErr, problems: tc.problems}
			var clientProvider llm.Provider
			var clientKey, clientURL string
			opts := &TestServerOpts{
				License: &fleet.LicenseInfo{Tier: fleet.TierFree},
				AIProviderClient: func(provider llm.Provider, key, baseURL string) (llm.Client, error) {
					clientProvider, clientKey, clientURL = provider, key, baseURL
					return client, nil
				},
			}
			svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, opts)
			ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})

			dsAppConfig := &fleet.AppConfig{
				OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
				ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org", AIFeaturesDisabled: tc.aiDisabled},
				AIProvider:     tc.stored.settings,
			}
			var saved *fleet.AppConfig
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return dsAppConfig, nil }
			ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
				saved = conf.Copy()
				*dsAppConfig = *conf
				return nil
			}
			ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return []*fleet.ABMToken{}, nil }
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) { return []*fleet.VPPTokenDB{}, nil }
			ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
				require.Equal(t, []fleet.MDMAssetName{fleet.MDMAssetAIProviderAPIKey}, names)
				if tc.stored.keyErr != nil {
					return nil, tc.stored.keyErr
				}
				if !tc.stored.settings.Configured() {
					return nil, newNotFoundError()
				}
				key := storedKey
				if tc.stored.settings.BaseURL != "" {
					key = "anthropic " + tc.stored.settings.BaseURL + "\n" + storedKey
				}
				return map[fleet.MDMAssetName]fleet.MDMConfigAsset{
					fleet.MDMAssetAIProviderAPIKey: {Name: fleet.MDMAssetAIProviderAPIKey, Value: []byte(key)},
				}, nil
			}
			var insertedKey string
			ds.ReplaceMDMConfigAssetsFunc = func(ctx context.Context, assets []fleet.MDMConfigAsset, _ sqlx.ExtContext) error {
				require.Len(t, assets, 1)
				require.Equal(t, fleet.MDMAssetAIProviderAPIKey, assets[0].Name)
				insertedKey = string(assets[0].Value)
				return nil
			}
			var deleted bool
			ds.DeleteMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName) error {
				require.Equal(t, []fleet.MDMAssetName{fleet.MDMAssetAIProviderAPIKey}, names)
				deleted = true
				return nil
			}
			var activities []activity_api.ActivityDetails
			opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, act activity_api.ActivityDetails) error {
				switch act.(type) {
				case fleet.ActivityTypeChangedAIProvider, fleet.ActivityTypeEditedCustomAIProvider:
					activities = append(activities, act)
				}
				return nil
			}

			modified, err := svc.ModifyAppConfig(ctx, []byte(tc.body), fleet.ApplySpecOptions{Overwrite: tc.gitOps, DryRun: tc.dryRun})

			if tc.want.checkedKey != "" {
				require.True(t, client.checked, "expected the provider check")
				require.Equal(t, tc.want.checkedKey, clientKey)
				require.Equal(t, tc.want.checkedURL, clientURL)
				require.EqualValues(t, requestedProvider(tc.body, tc.stored.settings), clientProvider)
				require.Positive(t, client.deadline)
				require.LessOrEqual(t, client.deadline, aiProviderCheckTimeout)
			} else {
				require.False(t, client.checked, "expected no provider check")
			}

			switch {
			case len(tc.want.errs) > 0:
				invalid, ok := errors.AsType[*fleet.InvalidArgumentError](err)
				require.True(t, ok, "want a 422, got %v", err)
				got := map[string]string{}
				for _, e := range invalid.Invalid() {
					got[e["name"]] = e["reason"]
				}
				require.Equal(t, tc.want.errs, got)
			case tc.want.errContains != "":
				require.ErrorContains(t, err, tc.want.errContains)
				_, isInvalid := errors.AsType[*fleet.InvalidArgumentError](err)
				require.False(t, isInvalid)
			default:
				require.NoError(t, err)
			}
			if err != nil || tc.dryRun {
				require.False(t, ds.SaveAppConfigFuncInvoked)
				require.False(t, ds.ReplaceMDMConfigAssetsFuncInvoked)
				require.False(t, ds.DeleteMDMConfigAssetsByNameFuncInvoked)
				require.Empty(t, activities)
				return
			}

			require.Equal(t, tc.want.insertedKey, insertedKey)
			require.Equal(t, tc.want.deleted, deleted)
			if tc.want.activity != nil {
				require.Equal(t, []activity_api.ActivityDetails{tc.want.activity}, activities)
			} else {
				require.Empty(t, activities)
			}
			require.Equal(t, *tc.want.saved, saved.AIProvider, "the saved config never has the key")
			if tc.want.saved.Configured() {
				require.Equal(t, fleet.MaskedPassword, modified.AIProvider.APIKey)
			} else {
				require.Empty(t, modified.AIProvider.APIKey)
			}
		})
	}
}

// requestedProvider is the provider a request sets, or the stored one when it doesn't set one.
func requestedProvider(body string, stored fleet.AIProviderSettings) string {
	var req struct {
		AIProvider *struct {
			Provider *string `json:"provider"`
		} `json:"ai_provider"`
	}
	if err := json.Unmarshal([]byte(body), &req); err == nil && req.AIProvider != nil && req.AIProvider.Provider != nil {
		return *req.AIProvider.Provider
	}
	return stored.Provider
}
