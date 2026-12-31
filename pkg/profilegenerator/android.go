package profilegenerator

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/schema"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
)

var unspecifiedEnumValue = regexp.MustCompile(`_UNSPECIFIED$`)

// maxAndroidSchemaDepth is far deeper than Google nests a Policy, which is a few levels.
const maxAndroidSchemaDepth = 32

// androidSchema is Google's Android Management API Policy, rendered as one tree rooted at Policy with every $ref
// expanded in place, so each field appears at the exact path it is written at.  Left as $refs, the model has to
// resolve them itself, and a nested key put at the wrong level is silently discarded by Google rather than rejected.
// Google's refs have no cycles, so a nesting deeper than maxAndroidSchemaDepth is a regenerated schema that has one,
// which would otherwise expand forever.
var androidSchema = sync.OnceValues(func() (string, error) { return renderAndroidSchema(schema.AndroidPolicy()) })

func renderAndroidSchema(data []byte) (string, error) {
	schemasByName, err := jsjson.Parse(data)
	if err != nil {
		return "", fmt.Errorf("reading the Android policy schema: %w", err)
	}
	// Each item is a finished line, or a schema whose properties still need expanding into lines in its place, so a
	// nested object's fields land between its opening and closing braces.
	type toExpand struct {
		schemaName string
		depth      int
	}
	pending := []any{toExpand{schemaName: "Policy"}}
	var lines []string
	for len(pending) > 0 {
		item := pending[0]
		pending = pending[1:]
		line, ok := item.(string)
		if ok {
			lines = append(lines, line)
			continue
		}
		next := item.(toExpand)
		if next.depth > maxAndroidSchemaDepth {
			return "", fmt.Errorf("the Android policy schema nests %s more than %d levels deep, so its refs have a cycle", next.schemaName, maxAndroidSchemaDepth)
		}
		indent := strings.Repeat("  ", next.depth)
		properties := field(field(schemasByName, next.schemaName), "properties")
		var expanded []any
		for _, name := range properties.OrderedKeys() {
			property := properties.Fields[name]
			isArray := field(property, "type").Kind == jsjson.String && field(property, "type").String == "array"
			valueSchema := property
			if isArray {
				valueSchema = field(property, "items")
			}
			var deprecated, description string
			if isTruthy(field(property, "deprecated")) {
				deprecated = "DEPRECATED "
			}
			if text := field(property, "description"); isTruthy(text) {
				description = " -- " + jsjson.ToString(text)
			}
			if ref := field(valueSchema, "$ref"); isTruthy(ref) && isTruthy(field(schemasByName, jsjson.ToString(ref))) {
				opening, closing := "{", "}"
				if isArray {
					opening, closing = "[{", "}]"
				}
				expanded = append(expanded,
					indent+name+": "+deprecated+opening+description,
					toExpand{schemaName: jsjson.ToString(ref), depth: next.depth + 1},
					indent+closing,
				)
				continue
			}
			valueType := androidValueType(valueSchema)
			if isArray {
				valueType = "[" + valueType + "]"
			}
			expanded = append(expanded, indent+name+": "+deprecated+valueType+description)
		}
		pending = append(expanded, pending...)
	}
	return strings.Join(lines, "\n"), nil
}

// androidValueType is what a field takes.  *_UNSPECIFIED is Google's "not set" value: writing it is the same as leaving
// the field out, so listing it only gives the model a way to produce a profile that does nothing.
func androidValueType(valueSchema jsjson.Value) string {
	switch format := jsjson.ToString(field(valueSchema, "format")); {
	case isTruthy(field(valueSchema, "enum")):
		var values []string
		for _, value := range field(valueSchema, "enum").Items {
			if text := jsjson.ToString(value); !unspecifiedEnumValue.MatchString(text) {
				values = append(values, text)
			}
		}
		return strings.Join(values, "|")
	case format == "int64":
		return "int64 as a quoted string"
	case format == "google-duration":
		return `duration as a quoted string of seconds, e.g. "86400s"`
	case jsjson.ToString(field(valueSchema, "type")) == "object":
		return "free-form object"
	}
	if valueType, ok := valueSchema.Get("type"); ok {
		return jsjson.ToString(valueType)
	}
	return "undefined"
}

// androidPrompts is the system and user prompts that generate an Android policy.  The system prompt is the same for
// every request, so it can be cached.
func androidPrompts(instructions string) (system, user string, err error) {
	rendered, err := androidSchema()
	if err != nil {
		return "", "", err
	}
	rules := slices.Concat(sharedRules, []string{sharedRuleEscapeNewlines}, androidRules, fleetRules, androidFleetRules, deliveryNotesRules)
	system = systemPromptFor(androidProfileDescription, androidReferences, androidSchemaDescription, rendered, rules, lighterResponseShape)
	return system, userPromptFor(androidProfileDescription, instructions, nil), nil
}

func (g *Generator) generateAndroid(ctx context.Context, instructions string) (*Result, error) {
	startedAt := time.Now()
	system, user, err := androidPrompts(instructions)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building the Android prompts")
	}
	configuredAt := time.Now()
	result := &Result{ProfileType: ProfileTypeAndroid}
	rawResult, err := g.generateProfile(ctx, g.models.Android, llm.Request{CachedSystemPrompt: system, Prompt: user}, startedAt, result)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "generating an Android policy")
	}
	result.Timings = Timings{Configuration: configuredAt.Sub(startedAt), Generation: time.Since(configuredAt)}
	profile, ok := g.usableProfile(ctx, *rawResult, ProfileTypeAndroid, instructions, result)
	if !ok {
		return result, nil
	}
	result.Profile = &GeneratedProfile{
		Profile:            profile,
		ProfileFilename:    jsjson.ToString(field(*rawResult, "profileFilename")),
		Items:              enforcedSettingsFrom(field(*rawResult, "settingsEnforced")),
		AdditionalProfiles: []AdditionalProfile{},
	}
	if notes := field(*rawResult, "deliveryNotes"); isTruthy(notes) {
		result.Profile.DeliveryNotes = jsjson.ToString(notes)
	}
	return result, nil
}
