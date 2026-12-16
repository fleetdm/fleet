package profilegenerator

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jstext"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/google/uuid"
)

// ModelSettings is how one kind of request is sent to the model.
type ModelSettings struct {
	Model           string
	Effort          string
	DisableThinking bool
}

// Models is the model settings for each kind of request.
type Models struct {
	// WindowsAreaLookup picks the CSP areas a Windows profile needs.
	WindowsAreaLookup ModelSettings
	// Windows generates a Windows profile.
	Windows ModelSettings
	// AppleRouter decides whether an Apple profile is a declaration or a .mobileconfig.
	AppleRouter ModelSettings
	// Mobileconfig generates a .mobileconfig.
	Mobileconfig ModelSettings
	// DDM generates a declaration.
	DDM ModelSettings
	// Android generates an Android policy.
	Android ModelSettings
	// NameAndDescription names and describes a profile while it is generated.
	NameAndDescription ModelSettings
	// PolicyAutofill describes an osquery policy from its SQL.
	PolicyAutofill ModelSettings
}

// FleetdmComModels is the settings tuned against the test suite.
//
// Each profile type is generated with the cheapest configuration measured to clear the test suite's 95% bar and its
// latency budget.  Sonnet 5.5 at low effort was the only model to clear both for every type when models were
// compared.  Turning its thinking off roughly halves the slowest Windows and .mobileconfig generations without losing
// accuracy; declarations are short enough that thinking does not make them slow.  The area lookup is a lookup rather
// than a judgement, so it uses the small model.  The Apple router uses Sonnet because Haiku routed 91-93% of the test
// cases correctly, missing keys it had been shown in an index this long, where Sonnet routed 96%, for about 0.8 seconds
// more.
var FleetdmComModels = Models{
	WindowsAreaLookup: ModelSettings{Model: "claude-haiku-5-5", Effort: llm.EffortLow, DisableThinking: true},
	Windows:           ModelSettings{Model: "claude-sonnet-5-5", Effort: llm.EffortLow, DisableThinking: true},
	AppleRouter:       ModelSettings{Model: "claude-sonnet-5-5", DisableThinking: true},
	Mobileconfig:      ModelSettings{Model: "claude-sonnet-5-5", Effort: llm.EffortLow, DisableThinking: true},
	DDM:               ModelSettings{Model: "claude-sonnet-5-5", Effort: llm.EffortLow},
	Android:           ModelSettings{Model: "claude-sonnet-5-5", Effort: llm.EffortLow, DisableThinking: true},
	// Naming has to finish well inside Fleet's 10 seconds, so it uses the small model.
	NameAndDescription: ModelSettings{Model: "claude-haiku-5-5", Effort: llm.EffortLow, DisableThinking: true},
	// Policy autofill's model, which isn't one the profile generator's models were chosen with.
	PolicyAutofill: ModelSettings{Model: "claude-haiku-4-5"},
}

// BYOModels is the settings for a customer's own models: low for naming, lookups, and policy autofill, and high for
// the Apple router and every generation, all at low effort, with thinking on or off as in FleetdmComModels.
func BYOModels(low, high string) Models {
	models := FleetdmComModels
	for _, settings := range models.LowModelCalls() {
		settings.Model, settings.Effort = low, llm.EffortLow
	}
	for _, settings := range models.HighModelCalls() {
		settings.Model, settings.Effort = high, llm.EffortLow
	}
	return models
}

// LowModelCalls is the calls a customer's low model makes, as pointers into m, so call it on a copy of
// FleetdmComModels rather than on the variable itself.
func (m *Models) LowModelCalls() []*ModelSettings {
	return []*ModelSettings{&m.WindowsAreaLookup, &m.NameAndDescription, &m.PolicyAutofill}
}

// HighModelCalls is the calls a customer's high model makes.
func (m *Models) HighModelCalls() []*ModelSettings {
	return []*ModelSettings{&m.Windows, &m.AppleRouter, &m.Mobileconfig, &m.DDM, &m.Android}
}

// Generator generates profiles with one provider's models.
type Generator struct {
	client llm.Client
	models Models
	logger *slog.Logger
	// newUUID and newToken make a .mobileconfig's PayloadUUIDs and the random segment that keeps its identifiers
	// unique.  Tests replace them.
	newUUID  func() string
	newToken func() string
	// deadlineScale stretches the Apple router's and naming's deadlines; see SetLatencyBudget.
	deadlineScale float64
}

// New returns a generator that sends its requests with client.
func New(client llm.Client, models Models, logger *slog.Logger) *Generator {
	return &Generator{client: client, models: models, logger: logger, newUUID: uuid.NewString, newToken: randomToken, deadlineScale: 1}
}

// fleetWait is how long Fleet waits for a profile, which the Apple router's and naming's deadlines are set to fit.
const fleetWait = 10 * time.Second

// SetLatencyBudget stretches the Apple router's and naming's deadlines in proportion to how long the caller waits for a
// profile, when that's longer than Fleet's 10 seconds, so models too slow for Fleet's deadlines can still be measured.
// A shorter budget leaves them as they are.  Call it before the generator is used.
func (g *Generator) SetLatencyBudget(budget time.Duration) {
	g.deadlineScale = max(1, float64(budget)/float64(fleetWait))
}

func (g *Generator) deadline(d time.Duration) time.Duration {
	return time.Duration(float64(d) * g.deadlineScale)
}

// randomToken is 4 random bytes in hex.
func randomToken() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Result is a generation's outcome.  A profile that couldn't be generated is a Result, not an error: the model
// declined, or answered with something that isn't a usable profile.
type Result struct {
	ProfileType ProfileType
	// Profile is nil when no profile was generated.
	Profile *GeneratedProfile
	// Reason is why no profile was generated, when the model said.
	Reason string
	// Refused is the model declining to answer at all.
	Refused bool
	// ContentDidNotMatchProfileType is a generation that went wrong rather than a decline: the model's profile wasn't
	// the profile type asked for.
	ContentDidNotMatchProfileType bool

	// Route is how an Apple request was routed.
	Route *AppleRoute
	// ApplePayloadTypesProvided is the payload types a .mobileconfig's model was shown in detail, empty when it was
	// shown every one.
	ApplePayloadTypesProvided []string
	// WindowsCSPAreasProvided is the CSP areas whose nodes the model was shown, in the order they were picked, so a
	// profile written from the wrong areas can be told from one written from the right areas badly.
	WindowsCSPAreasProvided []string
	// ADMXTemplatesProvided is every third-party template whose policies the model was shown, which is a superset of
	// the ones the profile ends up using.
	ADMXTemplatesProvided []string
	Timings               Timings
}

// GeneratedProfile is a generated profile, in the shape Fleet reads.
type GeneratedProfile struct {
	Profile            string              `json:"profile"`
	ProfileFilename    string              `json:"profileFilename"`
	DeliveryNotes      string              `json:"deliveryNotes"`
	Items              []EnforcedSetting   `json:"items"`
	AdditionalProfiles []AdditionalProfile `json:"additionalProfiles"`
}

// Timings splits a slow generation into slow routing, a slow lookup, or a slow generation.
type Timings struct {
	Routing       time.Duration
	Configuration time.Duration
	Generation    time.Duration
}

const (
	// A generation retried after this long would finish after Fleet has stopped waiting: a rate limit or an overloaded
	// API usually clears within a second, and a generation takes up to 5.
	retryWithin = 4 * time.Second
	retryDelay  = time.Second
)

// Generate generates a profile for a platform from an IT admin's instructions.  An error is instructions that are
// empty or longer than MaxInstructionsLength (ErrInstructionsTooLong), a failed request to the model, or a bug; an
// *llm.Error says whether the model answered.
func (g *Generator) Generate(ctx context.Context, platform Platform, instructions string) (*Result, error) {
	if err := checkInstructions(ctx, instructions); err != nil {
		return nil, err
	}
	switch platform {
	case PlatformApple:
		return g.generateApple(ctx, instructions)
	case PlatformWindows:
		return g.generateWindows(ctx, instructions)
	case PlatformAndroid:
		return g.generateAndroid(ctx, instructions)
	}
	return nil, ctxerr.Errorf(ctx, "unsupported platform %q", platform)
}

func (g *Generator) generateWindows(ctx context.Context, instructions string) (*Result, error) {
	startedAt := time.Now()
	reference, err := loadWindowsReference()
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "reading the Windows CSP reference")
	}
	index := reference.windowsAreaIndexFor(instructions)

	cached, uncached, lookupPrompt := index.lookupPrompts(instructions)
	lookupAnswer, err := g.prompt(ctx, g.models.WindowsAreaLookup, llm.Request{CachedSystemPrompt: cached, SystemPrompt: uncached, Prompt: lookupPrompt})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctxerr.Wrap(ctx, err, "looking up the Windows CSP areas a request touches")
		}
		// Not fatal: the areas then come from the keyword search alone, which is worse but still generates.  Failing
		// here would turn a degraded profile into no profile.
		g.logger.WarnContext(ctx, "looking up the Windows CSP areas a request touches failed, so the areas come from the keyword search alone", "err", err)
		lookupAnswer = nil
	}
	areas := index.areasToProvide(lookupAnswer, instructions)
	system, user, admxTemplates := index.windowsPrompts(instructions, areas)
	configuredAt := time.Now()

	result := &Result{ProfileType: ProfileTypeCSP, WindowsCSPAreasProvided: areas, ADMXTemplatesProvided: admxTemplates}
	rawResult, err := g.generateProfile(ctx, g.models.Windows, llm.Request{SystemPrompt: system, Prompt: user}, startedAt, result)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "generating a Windows profile")
	}
	result.Timings = Timings{Configuration: configuredAt.Sub(startedAt), Generation: time.Since(configuredAt)}

	// The model's answer, with the profile written from its commands where it returned commands.
	response := *rawResult
	if response.Kind == jsjson.Object && !isTruthy(field(response, "couldNotGenerateProfile")) {
		response = withWindowsProfileWrittenFromCommands(reference, response)
	}
	profile, ok := g.usableProfile(ctx, response, ProfileTypeCSP, instructions, result)
	if !ok {
		return result, nil
	}
	if reason := windowsCSPItCannotWrite(profile); reason != "" {
		result.Reason = reason
		return result, nil
	}

	generated := &GeneratedProfile{
		Profile:            profile,
		ProfileFilename:    jsjson.ToString(field(response, "profileFilename")),
		Items:              enforcedSettingsFrom(field(response, "settingsEnforced")),
		AdditionalProfiles: []AdditionalProfile{},
	}
	if notes := field(response, "deliveryNotes"); isTruthy(notes) {
		generated.DeliveryNotes = jsjson.ToString(notes)
	}
	var defaultNotes []string
	generated.Profile, defaultNotes = withADMXDataDefaults(reference, generated.Profile)
	generated.DeliveryNotes = joinNotes(slices.Concat([]string{generated.DeliveryNotes}, notesOnWindowsNodesThatMayDoNothing(reference, generated.Profile), defaultNotes)...)
	withInstalls, err := addADMXInstallCommands(reference, generated.Profile)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "adding ADMX install commands")
	}
	generated.Profile = withInstalls.Profile
	if withInstalls.ADMXInstallProfiles != nil {
		generated.AdditionalProfiles = withInstalls.ADMXInstallProfiles
	}
	generated.DeliveryNotes = joinNotes(append([]string{generated.DeliveryNotes}, withInstalls.DeliveryNotes...)...)
	generated.DeliveryNotes = withChromeHomepageNote(generated.Profile, generated.DeliveryNotes)
	generated.DeliveryNotes = joinNotes(generated.DeliveryNotes, windowsPasswordPolicyNote(generated.Profile, instructions), windowsHelloTenantNote(generated.Profile))
	generated.DeliveryNotes = joinNotes(generated.DeliveryNotes, removableStorageNote(generated.Profile), wallpaperNote(generated.Profile))
	generated.DeliveryNotes = joinNotes(append([]string{generated.DeliveryNotes}, accountLockoutNotes(generated.Profile)...)...)
	// First, since it locks everyone out of the device rather than one account.
	generated.DeliveryNotes = joinNotes(bitLockerRecoveryNote(generated.Profile), generated.DeliveryNotes)
	result.Profile = generated
	return result, nil
}

// generateProfile sends the request that generates a profile, and reads the model's answer.  A refusal is the model
// declining to answer at all, which the admin sees the same way as the model declining to write this particular
// profile, so it is answered as one, with the refusal marked on result.
func (g *Generator) generateProfile(ctx context.Context, settings ModelSettings, req llm.Request, startedAt time.Time, result *Result) (*jsjson.Value, error) {
	// A rate limit or an overloaded API usually clears within a second, and one retry fits in the latency budget only
	// early on.
	req.RetryBefore = startedAt.Add(retryWithin + retryDelay)
	rawResult, err := g.prompt(ctx, settings, req)
	if llmErr, ok := errors.AsType[*llm.Error](err); ok && llmErr.Category == llm.CategoryRefused {
		refusal := jsjson.NewObject()
		refusal.Set("couldNotGenerateProfile", jsjson.Value{Kind: jsjson.Bool, Bool: true})
		result.Refused = true
		return &refusal, nil
	}
	return rawResult, err
}

// usableProfile is the profile in a response, or false with result saying why there's none.  A response missing any
// of the fields a profile needs isn't a usable profile, whatever else it holds.
func (g *Generator) usableProfile(ctx context.Context, response jsjson.Value, profileType ProfileType, instructions string, result *Result) (string, bool) {
	if response.Kind != jsjson.Object && response.Kind != jsjson.Array ||
		isTruthy(field(response, "couldNotGenerateProfile")) ||
		!isTruthy(field(response, "configurationProfile")) ||
		!isTruthy(field(response, "profileFilename")) ||
		!isTruthy(field(response, "settingsEnforced")) {
		if reason := field(response, "reasonWhyAProfileCouldNotBeGenerated"); isTruthy(reason) {
			result.Reason = jsjson.ToString(reason)
			if reason.Kind == jsjson.String {
				result.Reason = withoutLinks(reason.String)
			}
		}
		return "", false
	}

	profile := jsjson.ToString(field(response, "configurationProfile"))
	profile = withDoubleEscapedLineBreaksRepaired(profile, profileType)
	// The type is promised to whoever asked for it, so content of another type is a failed generation rather than a
	// profile: a .mobileconfig handed back as a declaration is rejected by an MDM, or worse, accepted.
	if !doesContentMatchProfileType(profile, profileType) {
		// The instructions themselves stay out of the log: admins put passwords and enrollment tokens in them.
		g.logger.WarnContext(ctx, "a generated profile did not look like its profile type, so it was treated as a failed generation", "profile_type", profileType, "instructions_length", jstext.Len(instructions))
		result.ContentDidNotMatchProfileType = true
		return "", false
	}
	return profile, true
}

// prompt sends one request with a kind of request's model settings, and reads the model's answer.
func (g *Generator) prompt(ctx context.Context, settings ModelSettings, req llm.Request) (*jsjson.Value, error) {
	req.Model, req.Effort, req.DisableThinking = settings.Model, settings.Effort, settings.DisableThinking
	resp, err := g.client.Prompt(ctx, req)
	if err != nil {
		return nil, err
	}
	answer, err := jsjson.Parse(resp.JSON)
	if err != nil {
		return nil, &llm.Error{Category: llm.CategoryUnreadable, ModelAnswered: true}
	}
	return &answer, nil
}

// withWindowsProfileWrittenFromCommands is a Windows response with its configurationProfile, settingsEnforced, and
// deliveryNotes written from the commands it holds, when it holds them.
//
// A response with an unusable command is a failed generation, with the reason it could not be written: a profile
// missing part of what the model chose is not the profile that was asked for.
func withWindowsProfileWrittenFromCommands(reference *windowsReference, rawResult jsjson.Value) jsjson.Value {
	commands := field(rawResult, "commands")
	if commands.Kind != jsjson.Array || len(commands.Items) == 0 {
		return rawResult
	}
	for _, command := range commands.Items {
		if command.Kind != jsjson.Object {
			return rawResult
		}
	}
	atomic := field(rawResult, "atomic")
	built := buildWindowsProfileFromCommands(reference, commands.Items, atomic.Kind == jsjson.Bool && atomic.Bool)

	response := jsjson.NewObject()
	for _, key := range rawResult.Keys {
		response.Set(key, rawResult.Fields[key])
	}
	if len(built.UnusableCommands) > 0 {
		response.Set("couldNotGenerateProfile", jsjson.Value{Kind: jsjson.Bool, Bool: true})
		response.Set("reasonWhyAProfileCouldNotBeGenerated", jsjson.Value{Kind: jsjson.String, String: joinNotes(built.UnusableCommands...)})
		return response
	}
	settings := jsjson.Value{Kind: jsjson.Array}
	for _, setting := range built.SettingsEnforced {
		item := jsjson.NewObject()
		item.Set("name", jsjson.Value{Kind: jsjson.String, String: setting.Name})
		item.Set("value", jsjson.Value{Kind: jsjson.String, String: setting.Value})
		settings.Items = append(settings.Items, item)
	}
	var modelNotes string
	if notes := field(rawResult, "deliveryNotes"); isTruthy(notes) {
		modelNotes = jsjson.ToString(notes)
	}
	response.Set("configurationProfile", jsjson.Value{Kind: jsjson.String, String: built.Profile})
	response.Set("settingsEnforced", settings)
	response.Set("deliveryNotes", jsjson.Value{Kind: jsjson.String, String: joinNotes(append([]string{modelNotes}, built.DeliveryNotes...)...)})
	return response
}

// enforcedSettingsFrom is the settings a response says its profile enforces.  A profile the model wrote itself comes
// with its own list, whose names and values are taken as text.
func enforcedSettingsFrom(settings jsjson.Value) []EnforcedSetting {
	enforced := []EnforcedSetting{}
	for _, setting := range settings.Items {
		var item EnforcedSetting
		if name, ok := setting.Get("name"); ok {
			item.Name = jsjson.ToString(name)
		}
		if value, ok := setting.Get("value"); ok {
			item.Value = jsjson.ToString(value)
		}
		enforced = append(enforced, item)
	}
	return enforced
}

// field is an object's member, or null when it has none.
func field(object jsjson.Value, key string) jsjson.Value {
	value, ok := object.Get(key)
	if !ok {
		return jsjson.Value{Kind: jsjson.Null}
	}
	return value
}
