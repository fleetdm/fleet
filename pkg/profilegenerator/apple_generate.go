package profilegenerator

import (
	"context"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
)

// payloadUUIDsSupplied is how many UUIDs a .mobileconfig's model is given for payloads that reference each other.  Every
// other PayloadUUID is added after generation, and a profile rarely needs more than a few references.
const payloadUUIDsSupplied = 4

func (g *Generator) generateApple(ctx context.Context, instructions string) (*Result, error) {
	startedAt := time.Now()
	schemas, err := loadAppleSchemas()
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "reading the Apple schemas")
	}
	route, err := g.routeApple(ctx, schemas, instructions)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "routing an Apple profile request")
	}
	result := &Result{ProfileType: route.ProfileType, Route: route}
	if route.Declined {
		result.Reason = withoutLinks(route.Reason)
		result.Timings = Timings{Routing: time.Since(startedAt)}
		return result, nil
	}
	routedAt := time.Now()

	profileType, settings := route.ProfileType, g.models.DDM
	var payloadUUIDs []string
	if profileType == ProfileTypeMobileconfig {
		settings = g.models.Mobileconfig
		for range payloadUUIDsSupplied {
			payloadUUIDs = append(payloadUUIDs, strings.ToUpper(g.newUUID()))
		}
	}
	prompts, err := applePromptsFor(schemas, profileType, instructions, route.ApplePayloadTypes, payloadUUIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building the Apple prompts")
	}
	result.ApplePayloadTypesProvided = prompts.payloadTypesProvided
	configuredAt := time.Now()

	// Only a system prompt that's the same for every request is worth caching.  The rest carry a schema narrowed for
	// this request, so caching them would only pay for writes.
	req := llm.Request{SystemPrompt: prompts.system, Prompt: prompts.user}
	if prompts.systemIsTheSameForEveryRequest {
		req = llm.Request{CachedSystemPrompt: prompts.system, Prompt: prompts.user}
	}
	rawResult, err := g.generateProfile(ctx, settings, req, startedAt, result)
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "generating a %s profile", profileType)
	}
	result.Timings = Timings{Routing: routedAt.Sub(startedAt), Configuration: configuredAt.Sub(routedAt), Generation: time.Since(configuredAt)}

	// The model's answer, with the document written from its payloads where it returned payloads.
	response := *rawResult
	if profileType == ProfileTypeMobileconfig && (response.Kind == jsjson.Object || response.Kind == jsjson.Array) && !isTruthy(field(response, "couldNotGenerateProfile")) {
		response = g.mobileconfigWrittenWithUserScope(schemas, response, route.PlatformsNamed)
	}
	profile, ok := g.usableProfile(ctx, response, profileType, instructions, result)
	if !ok {
		return result, nil
	}

	if profileType == ProfileTypeDDM {
		// An Identifier the admin didn't name ends in a random segment, so a second declaration of the same type
		// isn't rejected by an MDM that keys declarations on it, as Fleet does.
		if declaration, err := jsjson.Parse([]byte(profile)); err == nil {
			if unique, replaced := declarationWithUniqueIdentifier(declaration, instructions, g.newToken()); replaced {
				profile = unique
			}
		}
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
	if profileType == ProfileTypeDDM {
		generated.Profile, generated.DeliveryNotes = declarationWithUserScope(schemas, generated.Profile, generated.DeliveryNotes, route.PlatformsNamed)
	}

	forNotes := appleProfileForNotes{
		profileType:             profileType,
		profile:                 generated.Profile,
		platformsNamed:          route.PlatformsNamed,
		mobileconfigAlternative: route.MobileconfigAlternative,
		deliveryNotes:           generated.DeliveryNotes,
	}
	if payloads := field(*rawResult, "payloads"); profileType == ProfileTypeMobileconfig && payloads.Kind == jsjson.Array {
		forNotes.payloads = payloads.Items
		if profileSettings := field(*rawResult, "profileSettings"); profileSettings.Kind == jsjson.Object {
			forNotes.profileSettings = &profileSettings
		}
	}
	generated.DeliveryNotes = joinNotes(append([]string{generated.DeliveryNotes}, lifecycleNotes(schemas, forNotes)...)...)
	generated.DeliveryNotes = joinNotes(generated.DeliveryNotes, secretDataNote(profileType, generated.Profile))
	// First, since it is the one note that costs data.
	generated.DeliveryNotes = joinNotes(eraseWarning(profileType, generated.Profile), generated.DeliveryNotes)
	result.Profile = generated
	return result, nil
}

// mobileconfigWrittenWithUserScope is a .mobileconfig response scoped to the Mac's user channel when a payload needs
// it, with the document written from its payloads.  A response whose payloads need both of a Mac's channels can't be
// one profile, and is answered as a profile that couldn't be generated.
func (g *Generator) mobileconfigWrittenWithUserScope(schemas *appleSchemas, rawResult jsjson.Value, platformsNamed []string) jsjson.Value {
	response := rawResult
	if payloads := field(rawResult, "payloads"); payloads.Kind == jsjson.Array {
		profileSettings := field(rawResult, "profileSettings")
		if profileSettings.Kind != jsjson.Object {
			profileSettings = jsjson.NewObject()
		}
		var deliveryNotes string
		if notes := field(rawResult, "deliveryNotes"); notes.Kind == jsjson.String {
			deliveryNotes = notes.String
		}
		settings, notes, reason := mobileconfigUserScope(schemas, payloads.Items, profileSettings, deliveryNotes, platformsNamed)
		if reason != "" {
			declined := jsjson.NewObject()
			declined.Set("couldNotGenerateProfile", jsjson.Value{Kind: jsjson.Bool, Bool: true})
			declined.Set("reasonWhyAProfileCouldNotBeGenerated", jsjson.Value{Kind: jsjson.String, String: reason})
			return declined
		}
		response = rawResult.Clone()
		response.Set("profileSettings", settings)
		response.Set("deliveryNotes", jsjson.Value{Kind: jsjson.String, String: notes})
	}
	return mobileconfigWrittenFromPayloadSettings(schemas, response, g.newToken(), g.newUUID)
}
