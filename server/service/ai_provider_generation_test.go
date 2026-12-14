package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeAIProfileGenerator stands in for the generator Fleet makes for the customer's AI provider.
type fakeAIProfileGenerator struct {
	profile          *fleet.AIGeneratedProfile
	name, desc       string
	risks, fix       string
	err              error
	waitForDeadline  bool
	calls            []string
	deadlineInBudget time.Duration
}

func (g *fakeAIProfileGenerator) answer(ctx context.Context, call string) error {
	g.calls = append(g.calls, call)
	if deadline, ok := ctx.Deadline(); ok {
		g.deadlineInBudget = time.Until(deadline)
	}
	if g.waitForDeadline {
		<-ctx.Done()
		// The provider client reports a passed deadline as unreachable, with the context error as its cause.
		return &llm.Error{Category: llm.CategoryUnreachable}
	}
	return g.err
}

func (g *fakeAIProfileGenerator) GenerateProfile(ctx context.Context, platform, instructions string) (*fleet.AIGeneratedProfile, error) {
	if err := g.answer(ctx, "profile:"+platform+":"+instructions); err != nil {
		return nil, err
	}
	return g.profile, nil
}

func (g *fakeAIProfileGenerator) NameAndDescribeProfile(ctx context.Context, platform, instructions string) (string, string, error) {
	if err := g.answer(ctx, "name:"+platform+":"+instructions); err != nil {
		return "", "", err
	}
	return g.name, g.desc, nil
}

func (g *fakeAIProfileGenerator) InterpretPolicy(ctx context.Context, sql string) (string, string, error) {
	if err := g.answer(ctx, "policy:"+sql); err != nil {
		return "", "", err
	}
	return g.risks, g.fix, nil
}

type aiProviderGenerationTest struct {
	svc       fleet.Service
	ctx       context.Context
	ds        *mock.Store
	generator *fakeAIProfileGenerator
	// madeWith is the settings and key the generator was made with.
	madeWith    []string
	fleetdmCom  *fakeConfigProfileGenerator
	policyCalls *atomic.Int32
	counted     []string
}

const aiProviderTestKey = "sk-ant-generation-test" //nolint:gosec // G101: test value, not a real credential

// newAIProviderGenerationTest is a Fleet Free server with Anthropic configured and its key stored, and fakes for
// fleetdm.com's generator and policy autofill that count any call they get.
func newAIProviderGenerationTest(t *testing.T, storedKey string, keyErr error) *aiProviderGenerationTest {
	tt := &aiProviderGenerationTest{generator: &fakeAIProfileGenerator{}, fleetdmCom: newFakeConfigProfileGenerator(t)}

	tt.policyCalls = &atomic.Int32{}
	policySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tt.policyCalls.Add(1)
		_, _ = w.Write([]byte(`{"risks": "from fleetdm.com", "whatWillProbablyHappenDuringMaintenance": "from fleetdm.com"}`))
	}))
	t.Cleanup(policySrv.Close)
	policyURL := getHumanInterpretationFromOsquerySqlUrl
	getHumanInterpretationFromOsquerySqlUrl = policySrv.URL
	t.Cleanup(func() { getHumanInterpretationFromOsquerySqlUrl = policyURL })

	ds := new(mock.Store)
	tt.ds = ds
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		cfg := &fleet.AppConfig{}
		cfg.ServerSettings.ServerURL = "https://fleet.example.com"
		cfg.MDM.EnabledAndConfigured = true
		cfg.MDM.WindowsEnabledAndConfigured = true
		cfg.AIProvider = fleet.AIProviderSettings{
			Provider: fleet.AIProviderAnthropic,
			Models:   fleet.AIProviderModels{Low: "claude-low", High: "claude-high"},
		}
		return cfg, nil
	}
	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		require.Equal(t, []fleet.MDMAssetName{fleet.MDMAssetAIProviderAPIKey}, names, "only the AI provider's key is read, never fleetdm.com's secret")
		if keyErr != nil {
			return nil, keyErr
		}
		if storedKey == "" {
			return nil, newNotFoundError()
		}
		return map[fleet.MDMAssetName]fleet.MDMConfigAsset{fleet.MDMAssetAIProviderAPIKey: {Name: fleet.MDMAssetAIProviderAPIKey, Value: []byte(storedKey)}}, nil
	}
	ds.ExpandEmbeddedSecretsAndUpdatedAtFunc = func(ctx context.Context, document string) (string, *time.Time, error) {
		return document, nil, nil
	}
	ds.ValidateReferencedCustomHostVitalsFunc = func(ctx context.Context, documents []string) error { return nil }
	ds.IncrementAIGeneratedProfileCountFunc = func(ctx context.Context, platform string) error {
		tt.counted = append(tt.counted, platform)
		return nil
	}

	fleetConfig := config.TestConfig()
	fleetConfig.Server.PrivateKey = "test-private-key-not-used-by-mock"
	svc, ctx := newTestServiceWithConfig(t, ds, fleetConfig, nil, nil, &TestServerOpts{
		License: &fleet.LicenseInfo{Tier: fleet.TierFree},
		AIProfileGenerator: func(settings fleet.AIProviderSettings, apiKey string) (fleet.AIProfileGenerator, error) {
			tt.madeWith = append(tt.madeWith, settings.Provider+" "+settings.Models.Low+" "+settings.Models.High+" "+apiKey)
			return tt.generator, nil
		},
	})
	tt.svc, tt.ctx = svc, test.UserContext(ctx, test.UserAdmin)
	return tt
}

func (tt *aiProviderGenerationTest) requireFleetdmComNotCalled(t *testing.T) {
	t.Helper()
	assert.Zero(t, tt.fleetdmCom.calls.Load(), "fleetdm.com's generator was called")
	assert.Zero(t, tt.fleetdmCom.registrations.Load(), "Fleet registered with fleetdm.com")
	assert.Zero(t, tt.policyCalls.Load(), "fleetdm.com's policy autofill was called")
}

const passcodeDeclaration = `{"Type": "com.apple.configuration.passcode.settings", "Identifier": "com.example.passcode", "Payload": {"RequirePasscode": true}}` //nolint:gosec // G101: a test profile, not a credential

func TestAutofillWithAIProvider(t *testing.T) {
	t.Run("profile", func(t *testing.T) {
		tt := newAIProviderGenerationTest(t, aiProviderTestKey, nil)
		tt.generator.profile = &fleet.AIGeneratedProfile{ProfileType: "ddm", Profile: passcodeDeclaration, DeliveryNotes: "Notes."}

		profile, err := tt.svc.AutofillConfigProfileContent(tt.ctx, "  Require a passcode  ", "apple", 0)
		require.NoError(t, err)
		assert.Equal(t, &fleet.AutofilledConfigProfile{Type: fleet.AutofillConfigProfileTypeDeclaration, Content: passcodeDeclaration, DeliveryNotes: "Notes."}, profile)
		assert.Equal(t, []string{"anthropic claude-low claude-high " + aiProviderTestKey}, tt.madeWith)
		assert.Equal(t, []string{"profile:apple:Require a passcode"}, tt.generator.calls)
		assert.InDelta(t, autofillConfigProfileTimeout.Seconds(), tt.generator.deadlineInBudget.Seconds(), 1)
		assert.Equal(t, []string{"apple"}, tt.counted, "a BYO generation counts toward the usage stat")
		tt.requireFleetdmComNotCalled(t)
	})

	t.Run("name and description", func(t *testing.T) {
		tt := newAIProviderGenerationTest(t, aiProviderTestKey, nil)
		tt.generator.name, tt.generator.desc = "Passcode", "Requires a passcode."
		name, description, err := tt.svc.AutofillConfigProfileNameDescription(tt.ctx, "Require a passcode", "windows")
		require.NoError(t, err)
		assert.Equal(t, "Passcode", name)
		assert.Equal(t, "Requires a passcode.", description)
		assert.Equal(t, []string{"name:windows:Require a passcode"}, tt.generator.calls)
		assert.Empty(t, tt.counted)
		tt.requireFleetdmComNotCalled(t)
	})

	t.Run("policy", func(t *testing.T) {
		tt := newAIProviderGenerationTest(t, aiProviderTestKey, nil)
		tt.generator.risks, tt.generator.fix = "Risky.", "Fixed."
		risks, fix, err := tt.svc.AutofillPolicySql(tt.ctx, " SELECT 1; ")
		require.NoError(t, err)
		assert.Equal(t, "Risky.", risks)
		assert.Equal(t, "Fixed.", fix)
		assert.Equal(t, []string{"policy:SELECT 1;"}, tt.generator.calls)
		assert.InDelta(t, getHumanInterpretationFromOsquerySqlTimeout.Seconds(), tt.generator.deadlineInBudget.Seconds(), 1)
		tt.requireFleetdmComNotCalled(t)

		// Cut to what the policies table holds, as with fleetdm.com.
		tt.generator.risks, tt.generator.fix = stringOfLength(1<<16), stringOfLength(1<<16)
		risks, fix, err = tt.svc.AutofillPolicySql(tt.ctx, "SELECT 1;")
		require.NoError(t, err)
		assert.Len(t, risks, 1<<16-1)
		assert.Len(t, fix, 1<<16-1)
	})

	t.Run("generated profiles get the strict checks", func(t *testing.T) {
		tt := newAIProviderGenerationTest(t, aiProviderTestKey, nil)
		tt.generator.profile = &fleet.AIGeneratedProfile{ProfileType: "ddm", Profile: `{"Type": "com.apple.configuration.package", "Identifier": "com.example.package", "Payload": {}}`}
		_, err := tt.svc.AutofillConfigProfileContent(tt.ctx, "Install a package", "apple", 0)
		require.Error(t, err)
		assert.Empty(t, tt.counted)

		tt.generator.profile = &fleet.AIGeneratedProfile{ProfileType: "csp", Profile: passcodeDeclaration}
		_, err = tt.svc.AutofillConfigProfileContent(tt.ctx, "Require a passcode", "apple", 0)
		requireAutofillError(t, err, "base", "couldn't read", false)

		tt.generator.profile = &fleet.AIGeneratedProfile{ProfileType: "ddm", Profile: passcodeDeclaration, AdditionalProfiles: 1}
		_, err = tt.svc.AutofillConfigProfileContent(tt.ctx, "Require a passcode", "apple", 0)
		requireAutofillError(t, err, "natural_language_instructions", "more than one file", true)
	})
}

func TestAutofillWithAIProviderFailures(t *testing.T) {
	for category, reason := range map[llm.Category]string{
		llm.CategoryInvalidKey:    fleet.AIProviderInvalidKeyReason,
		llm.CategoryNoAccess:      fleet.AIProviderInvalidKeyReason,
		llm.CategoryNoCredits:     fleet.AIProviderNoCreditsReason,
		llm.CategoryUnreachable:   fleet.AIProviderUnreachableReason,
		llm.CategoryRateLimited:   fleet.AIProviderRateLimitedReason,
		llm.CategoryModelNotFound: fleet.AIProviderModelNotFoundReason,
	} {
		t.Run(string(category), func(t *testing.T) {
			tt := newAIProviderGenerationTest(t, aiProviderTestKey, nil)
			tt.generator.err = &llm.Error{Category: category, StatusCode: 400}

			_, err := tt.svc.AutofillConfigProfileContent(tt.ctx, "Require a passcode", "apple", 0)
			requireAIProviderError(t, err, fleet.AutofillConfigProfileContentErrorMessage, reason)
			_, _, err = tt.svc.AutofillConfigProfileNameDescription(tt.ctx, "Require a passcode", "apple")
			requireAIProviderError(t, err, fleet.AutofillConfigProfileNameDescriptionErrorMessage, reason)
			_, _, err = tt.svc.AutofillPolicySql(tt.ctx, "SELECT 1;")
			requireAIProviderError(t, err, fleet.AutofillPolicyErrorMessage, reason)
			tt.requireFleetdmComNotCalled(t)
		})
	}

	t.Run("no usable key", func(t *testing.T) {
		for name, keyErr := range map[string]error{"none stored": nil, "undecryptable": fleet.ErrMDMConfigAssetUndecryptable} {
			tt := newAIProviderGenerationTest(t, "", keyErr)
			_, err := tt.svc.AutofillConfigProfileContent(tt.ctx, "Require a passcode", "apple", 0)
			requireAIProviderError(t, err, fleet.AutofillConfigProfileContentErrorMessage, fleet.AIProviderInvalidKeyReason)
			_, _, err = tt.svc.AutofillPolicySql(tt.ctx, "SELECT 1;")
			requireAIProviderError(t, err, fleet.AutofillPolicyErrorMessage, fleet.AIProviderInvalidKeyReason)
			assert.Empty(t, tt.madeWith, name)
			tt.requireFleetdmComNotCalled(t)
		}
	})

	t.Run("key read failure", func(t *testing.T) {
		tt := newAIProviderGenerationTest(t, "", errors.New("connection refused"))
		_, err := tt.svc.AutofillConfigProfileContent(tt.ctx, "Require a passcode", "apple", 0)
		require.ErrorContains(t, err, "connection refused")
		_, isAutofillErr := errors.AsType[*fleet.AutofillConfigProfileError](err)
		assert.False(t, isAutofillErr)
	})

	t.Run("timeouts", func(t *testing.T) {
		timeout, policyTimeout := autofillConfigProfileTimeout, getHumanInterpretationFromOsquerySqlTimeout
		autofillConfigProfileTimeout, getHumanInterpretationFromOsquerySqlTimeout = 50*time.Millisecond, 50*time.Millisecond
		t.Cleanup(func() {
			autofillConfigProfileTimeout, getHumanInterpretationFromOsquerySqlTimeout = timeout, policyTimeout
		})

		tt := newAIProviderGenerationTest(t, aiProviderTestKey, nil)
		tt.generator.waitForDeadline = true
		_, err := tt.svc.AutofillConfigProfileContent(tt.ctx, "Require a passcode", "apple", 0)
		requireAutofillError(t, err, "base", "The AI service timed out.", false)
		_, _, err = tt.svc.AutofillConfigProfileNameDescription(tt.ctx, "Require a passcode", "apple")
		requireAutofillError(t, err, "base", "The AI service timed out.", false)
		_, _, err = tt.svc.AutofillPolicySql(tt.ctx, "SELECT 1;")
		_, isAutofillErr := errors.AsType[AutofillError](err)
		assert.True(t, isAutofillErr, "a policy autofill timeout is today's AutofillError: %v", err)

		// The generator's own naming deadline is a timeout too.
		tt.generator.waitForDeadline = false
		tt.generator.err = errors.Join(context.DeadlineExceeded, errors.New("naming took too long"))
		_, _, err = tt.svc.AutofillConfigProfileNameDescription(tt.ctx, "Require a passcode", "apple")
		requireAutofillError(t, err, "base", "The AI service timed out.", false)
	})

	t.Run("canceled", func(t *testing.T) {
		tt := newAIProviderGenerationTest(t, aiProviderTestKey, nil)
		tt.generator.waitForDeadline = true
		for name, call := range map[string]func(context.Context) error{
			"profile": func(ctx context.Context) error {
				_, err := tt.svc.AutofillConfigProfileContent(ctx, "Require a passcode", "apple", 0)
				return err
			},
			"name": func(ctx context.Context) error {
				_, _, err := tt.svc.AutofillConfigProfileNameDescription(ctx, "Require a passcode", "apple")
				return err
			},
			"policy": func(ctx context.Context) error {
				_, _, err := tt.svc.AutofillPolicySql(ctx, "SELECT 1;")
				return err
			},
		} {
			ctx, cancel := context.WithCancel(tt.ctx)
			time.AfterFunc(20*time.Millisecond, cancel)
			err := call(ctx)
			require.ErrorIs(t, err, context.Canceled, name)
			_, isAutofillErr := errors.AsType[*fleet.AutofillConfigProfileError](err)
			assert.False(t, isAutofillErr, name)
		}
	})

	t.Run("declines and unusable answers", func(t *testing.T) {
		tt := newAIProviderGenerationTest(t, aiProviderTestKey, nil)
		tt.generator.err = &fleet.AIGenerationDeclinedError{Reason: "Fleet can't do that."}
		_, err := tt.svc.AutofillConfigProfileContent(tt.ctx, "Do something", "apple", 0)
		requireAutofillError(t, err, "natural_language_instructions", "Fleet can't do that.", true)
		tt.generator.err = &fleet.AIGenerationDeclinedError{}
		_, err = tt.svc.AutofillConfigProfileContent(tt.ctx, "Do something", "apple", 0)
		requireAutofillError(t, err, "natural_language_instructions", "The AI couldn't generate a configuration profile", true)
		_, _, err = tt.svc.AutofillConfigProfileNameDescription(tt.ctx, "Do something", "apple")
		requireAutofillError(t, err, "base", "The AI service is unavailable.", false)

		// The policy prompt has no decline of its own, so a refusal is the existing failure.
		tt.generator.err = &llm.Error{Category: llm.CategoryRefused, ModelAnswered: true}
		_, _, err = tt.svc.AutofillPolicySql(tt.ctx, "SELECT 1;")
		_, isAutofillErr := errors.AsType[AutofillError](err)
		assert.True(t, isAutofillErr, "a policy decline is today's AutofillError: %v", err)

		for _, unusable := range []error{fleet.ErrAIGenerationUnusable, &llm.Error{Category: llm.CategoryUnreadable, ModelAnswered: true}} {
			tt.generator.err = unusable
			_, err = tt.svc.AutofillConfigProfileContent(tt.ctx, "Require a passcode", "apple", 0)
			requireAutofillError(t, err, "base", "couldn't read", false)
			_, _, err = tt.svc.AutofillConfigProfileNameDescription(tt.ctx, "Require a passcode", "apple")
			requireAutofillError(t, err, "base", "couldn't read", false)
			_, _, err = tt.svc.AutofillPolicySql(tt.ctx, "SELECT 1;")
			_, isAutofillErr := errors.AsType[AutofillError](err)
			assert.True(t, isAutofillErr, "an unusable policy answer is today's AutofillError: %v", err)
		}

		// A name the model left empty is unusable.
		tt.generator.err = nil
		_, _, err = tt.svc.AutofillConfigProfileNameDescription(tt.ctx, "Require a passcode", "apple")
		requireAutofillError(t, err, "base", "couldn't read", false)
		tt.requireFleetdmComNotCalled(t)
	})

	t.Run("checks before generating stay", func(t *testing.T) {
		tt := newAIProviderGenerationTest(t, aiProviderTestKey, nil)
		_, err := tt.svc.AutofillConfigProfileContent(tt.ctx, stringOfLength(fleet.MaxAutofillConfigProfileInstructionsLength+1), "apple", 0)
		require.ErrorContains(t, err, "2,000 characters")
		_, err = tt.svc.AutofillConfigProfileContent(tt.ctx, "Require a passcode", "android", 0)
		require.ErrorContains(t, err, "'platform'")
		assert.Empty(t, tt.generator.calls)
		assert.Empty(t, tt.madeWith)
	})
}

func TestAutofillWithAIProviderWhenAIFeaturesAreDisabled(t *testing.T) {
	tt := newAIProviderGenerationTest(t, aiProviderTestKey, nil)
	appConfig := tt.ds.AppConfigFunc
	tt.ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		cfg, err := appConfig(ctx)
		cfg.ServerSettings.AIFeaturesDisabled = true
		return cfg, err
	}
	_, err := tt.svc.AutofillConfigProfileContent(tt.ctx, "Require a passcode", "apple", 0)
	require.ErrorContains(t, err, "AI features are disabled")
	_, _, err = tt.svc.AutofillConfigProfileNameDescription(tt.ctx, "Require a passcode", "apple")
	require.ErrorContains(t, err, "AI features are disabled")
	_, _, err = tt.svc.AutofillPolicySql(tt.ctx, "SELECT 1;")
	require.ErrorContains(t, err, "AI features are disabled")
	assert.Empty(t, tt.generator.calls)
}

func requireAIProviderError(t *testing.T, err error, message, reason string) {
	t.Helper()
	autofillErr, ok := errors.AsType[*fleet.AutofillConfigProfileError](err)
	require.True(t, ok, "want an AI provider error, got %v", err)
	assert.Equal(t, message, autofillErr.Message)
	assert.Equal(t, fleet.AIProviderErrorField, autofillErr.Field)
	assert.Equal(t, reason, autofillErr.Reason)
	assert.Equal(t, http.StatusUnprocessableEntity, autofillErr.StatusCode())
}

func stringOfLength(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = 'a'
	}
	return string(b)
}
