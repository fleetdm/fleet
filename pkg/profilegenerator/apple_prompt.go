package profilegenerator

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jstext"
)

var (
	saysDevicesAreNotSupervised = jstext.MustCompileRegexp(saysDevicesAreNotSupervisedPattern)
	assetReference              = regexp.MustCompile(`AssetReferences?$`)
	arrayType                   = regexp.MustCompile(`array`)
	dictionaryType              = regexp.MustCompile(`dictionary`)
)

// alwaysProvidedPayloadEntries aren't payload types: the keys every payload dict may carry, and the keys of the root
// dict.
var alwaysProvidedPayloadEntries = []string{"CommonPayloadKeys", "TopLevel"}

// maxSchemaDepth is where nesting stops paying for itself.  Keys at that depth still render, as `Parent{}`, but their
// contents do not: past three levels the braces describe the shape of Apple's YAML rather than anything the model has
// to get right.
const maxSchemaDepth = 3

// Every request for a declaration, and every .mobileconfig request the router named no payload types for, is shown
// the same whole schema, so each is rendered once.
var (
	wholeDeclarationSchema = sync.OnceValues(func() (string, error) {
		schemas, err := loadAppleSchemas()
		if err != nil {
			return "", err
		}
		return renderAppleEntries(fleetDeclarations(schemas), false, true), nil
	})
	wholeMobileconfigSchema = sync.OnceValues(func() (string, error) {
		schemas, err := loadAppleSchemas()
		if err != nil {
			return "", err
		}
		return renderAppleEntries(schemas.payloads, false, true), nil
	})
)

// fleetDeclarations is the declarations Fleet can deliver, without the asset references it can't.
func fleetDeclarations(schemas *appleSchemas) []appleEntry {
	var entries []appleEntry
	for _, entry := range schemas.declarations {
		if slices.Contains(declarationTypesFleetRejects, entry.Name) {
			continue
		}
		keys, lostARequiredKey := withoutAssetReferences(entry.Keys)
		if lostARequiredKey {
			continue
		}
		entry.Keys = keys
		entries = append(entries, entry)
	}
	return entries
}

// withoutAssetReferences is keys without the asset references Fleet can't deliver, at any depth.  A dictionary or
// array item that requires one goes with it, and so on up, so an optional part such as an app's password items is
// dropped while the rest of the declaration stays usable.  lostARequiredKey is whether a required key at this level
// had to go.
func withoutAssetReferences(keys []appleKey) (kept []appleKey, lostARequiredKey bool) {
	kept = []appleKey{}
	for _, key := range keys {
		goes := assetReference.MatchString(key.Key)
		if !goes && key.Subkeys != nil {
			var subkeys []appleKey
			subkeys, goes = withoutAssetReferences(key.Subkeys)
			key.Subkeys = subkeys
		}
		if goes {
			lostARequiredKey = lostARequiredKey || key.Required
			continue
		}
		kept = append(kept, key)
	}
	return kept, lostARequiredKey
}

// availabilityText is where a payload type or declaration applies, when Apple introduced, deprecated, or removed it
// there, and whether it needs a supervised device, e.g. "iOS 17.0+ supervised, macOS 14.0+ deprecated 26.0".
func availabilityText(lifecycle *appleLifecycle) string {
	var platforms []string
	for _, p := range platformsIn(lifecycle) {
		if p.Introduced == "" || p.Introduced == "n/a" {
			continue
		}
		parts := []string{p.Platform + " " + p.Introduced + "+"}
		if p.Supervised {
			parts = append(parts, "supervised")
		}
		if p.Deprecated != "" {
			parts = append(parts, "deprecated "+p.Deprecated)
		}
		if p.Removed != "" {
			parts = append(parts, "removed "+p.Removed)
		}
		platforms = append(platforms, strings.Join(parts, " "))
	}
	return strings.Join(platforms, ", ")
}

func platformsIn(lifecycle *appleLifecycle) []platformLifecycle {
	if lifecycle == nil {
		return nil
	}
	return lifecycle.Platforms
}

// lifecycleMarker is how a key's availability differs from what it sits in, e.g. "[only iOS]", "[iOS supervised]" or
// "[macOS removed 27.0]".  Empty for most keys, which have nothing of their own.
func lifecycleMarker(lifecycle, inherited *appleLifecycle) string {
	if lifecycle == nil {
		return ""
	}
	platformNames := lifecycle.availableOn()
	var parts []string
	if len(platformNames) > 0 && len(platformNames) < len(inherited.availableOn()) {
		parts = append(parts, "only "+strings.Join(platformNames, ", "))
	}
	for _, platformName := range platformNames {
		versions, _ := lifecycle.on(platformName)
		inheritedVersions, _ := inherited.on(platformName)
		var changes []string
		if versions.Supervised && !inheritedVersions.Supervised {
			changes = append(changes, "supervised")
		}
		if versions.Deprecated != "" && versions.Deprecated != inheritedVersions.Deprecated {
			changes = append(changes, "deprecated "+versions.Deprecated)
		}
		if versions.Removed != "" && versions.Removed != inheritedVersions.Removed {
			changes = append(changes, "removed "+versions.Removed)
		}
		if len(changes) > 0 {
			parts = append(parts, platformName+" "+strings.Join(changes, ", "))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "[" + strings.Join(parts, "; ") + "]"
}

// renderedKey is a key as the schema shows it: its name with the suffixes that mark its shape, what constrains its
// value, and how it reads inside its parent's braces.  isValueConstraint is whether the constraint is an allowed-value
// list or a range rather than Apple's gloss.
type renderedKey struct {
	label, constraint, inline string
	isValueConstraint         bool
}

func joinedValues(values []jsjson.Value, separator string) string {
	texts := make([]string, 0, len(values))
	for _, value := range values {
		texts = append(texts, jsjson.ToString(value))
	}
	return strings.Join(texts, separator)
}

func renderKey(key appleKey, depth int, inherited *appleLifecycle) renderedKey {
	lifecycle := key.SupportedOS
	if lifecycle == nil {
		lifecycle = inherited
	}
	marker := lifecycleMarker(key.SupportedOS, inherited)

	var shape string
	switch {
	case arrayType.MatchString(key.Type):
		shape = "[]"
	case dictionaryType.MatchString(key.Type):
		shape = "{}"
	}
	required := ""
	if key.Required {
		required = "*"
	}
	rendered := renderedKey{label: key.Key + shape + required + marker}

	// The default rides along with an allowed-value list or a range but not with a gloss, because a gloss is a
	// sentence of Apple's prose and `d=` tacked onto the end of one reads as part of the sentence.
	switch {
	case len(key.AllowedValues) > 0:
		rendered.constraint, rendered.isValueConstraint = "("+joinedValues(key.AllowedValues, "|")+")", true
	case key.Min != nil || key.Max != nil:
		var lowest, highest string
		if key.Min != nil {
			lowest = jsjson.ToString(*key.Min)
		}
		if key.Max != nil {
			highest = jsjson.ToString(*key.Max)
		}
		rendered.constraint, rendered.isValueConstraint = "("+lowest+"-"+highest+")", true
	default:
		rendered.constraint = key.Gloss
	}
	if rendered.isValueConstraint && key.Default != nil {
		rendered.constraint += " d=" + jsjson.ToString(*key.Default)
	}

	// An array's subkeys describe its element, which Apple names (PayloadContentItem, RangesItem): rendered as a key,
	// the name invites the model to write it, and the braces would call the array a dictionary.  So a dictionary
	// element contributes its keys, and a plain-value element what constrains its values.  The element is checked by
	// type, since ACME and SCEP subjects are arrays of arrays.
	var element *appleKey
	if shape == "[]" && len(key.Subkeys) > 0 {
		element = &key.Subkeys[0]
	}
	switch {
	case element != nil && dictionaryType.MatchString(element.Type) && len(element.Subkeys) > 0:
		rendered.inline = rendered.label + "{" + renderedSubkeys(element.Subkeys, depth, lifecycle) + "}"
	case element != nil:
		elementConstraint := cmp.Or(renderKey(*element, depth, lifecycle).constraint, rendered.constraint)
		rendered.inline = rendered.label + withPrefix(":", elementConstraint)
	case len(key.Subkeys) > 0:
		// The bare name rather than the label, since the braces already give its shape.
		rendered.inline = key.Key + required + marker + "{" + renderedSubkeys(key.Subkeys, depth, lifecycle) + "}"
	default:
		rendered.inline = rendered.label + withPrefix(":", rendered.constraint)
	}
	return rendered
}

func renderedSubkeys(subkeys []appleKey, depth int, lifecycle *appleLifecycle) string {
	if depth >= maxSchemaDepth {
		return ""
	}
	rendered := make([]string, 0, len(subkeys))
	for _, subkey := range subkeys {
		rendered = append(rendered, renderKey(subkey, depth+1, lifecycle).inline)
	}
	return strings.Join(rendered, ", ")
}

func withPrefix(prefix, s string) string {
	if s == "" {
		return ""
	}
	return prefix + s
}

// renderAppleEntries renders payload types or declarations for the prompt.  Most keys are a bare name in a
// comma-separated run, and a key earns its own line only when it carries something a name can't: an allowed-value
// list, a range, or Apple's gloss of what its values mean.  With describeKeys, affordable only once the payload types
// are narrowed, every key gets a line and Apple's description of it.  markChannelOnly marks the payload types a Mac
// installs on only one of its channels, which Fleet's rules refer to.
func renderAppleEntries(entries []appleEntry, describeKeys, markChannelOnly bool) string {
	var lines []string
	for _, entry := range entries {
		line := entry.Name
		if availability := availabilityText(entry.SupportedOS); availability != "" {
			line += "  [" + availability + "]"
		}
		switch {
		case markChannelOnly && len(entry.UserChannelOnly) > 0:
			line += "  (on " + strings.Join(entry.UserChannelOnly, ", ") + ": user channel only)"
		case markChannelOnly && len(entry.DeviceChannelOnly) > 0:
			line += "  (on " + strings.Join(entry.DeviceChannelOnly, ", ") + ": device channel only)"
		}
		lines = append(lines, line)

		var plainKeys, keysWithTheirOwnLine []string
		for _, key := range entry.Keys {
			rendered := renderKey(key, 0, entry.SupportedOS)
			hasSubkeys := len(key.Subkeys) > 0
			switch {
			case describeKeys:
				name := rendered.label
				if hasSubkeys {
					name = rendered.inline
				}
				var valueConstraint string
				if rendered.isValueConstraint {
					valueConstraint = rendered.constraint
				}
				keysWithTheirOwnLine = append(keysWithTheirOwnLine, "    "+joinNonEmpty("  ", name, valueConstraint, cmp.Or(key.Gloss, key.Description)))
			case hasSubkeys:
				plainKeys = append(plainKeys, rendered.inline)
			case rendered.constraint != "":
				keysWithTheirOwnLine = append(keysWithTheirOwnLine, "    "+rendered.label+"  "+rendered.constraint)
			default:
				plainKeys = append(plainKeys, rendered.label)
			}
		}
		if len(plainKeys) > 0 {
			lines = append(lines, "    "+strings.Join(plainKeys, ", "))
		}
		lines = append(lines, keysWithTheirOwnLine...)
	}
	return strings.Join(lines, "\n")
}

func joinNonEmpty(separator string, parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(part string) bool { return part == "" }), separator)
}

// applePrompts is the prompts that generate an Apple profile.
type applePrompts struct {
	system, user string
	// systemIsTheSameForEveryRequest is whether the system prompt can be cached: only a whole schema, without the rule
	// for devices that aren't supervised, which only a few requests get.
	systemIsTheSameForEveryRequest bool
	// payloadTypesProvided is the payload types the model was shown in detail, empty when it was shown every one.
	payloadTypesProvided []string
}

// applePromptsFor builds the prompts that generate a .mobileconfig or a declaration.  payloadTypes is the payload
// types the router named for a .mobileconfig; with none, the model is shown every payload type.  payloadUUIDs are the
// UUIDs a .mobileconfig's payloads can reference each other by.
func applePromptsFor(schemas *appleSchemas, profileType ProfileType, instructions string, payloadTypes, payloadUUIDs []string) (applePrompts, error) {
	isGivenTheSupervisionRule := saysDevicesAreNotSupervised.MatchString(instructions)
	var prompts applePrompts
	if profileType == ProfileTypeDDM {
		rules := slices.Concat(sharedRules, []string{sharedRuleEscapeNewlines}, ddmRules)
		if isGivenTheSupervisionRule {
			rules = append(rules, appleSupervisionRule("declaration type"))
		}
		rules = append(rules, failedAttemptLimitRule("MaximumFailedAttempts"))
		rules = slices.Concat(rules, fleetRules, ddmFleetRules, deliveryNotesRules)
		schema, err := wholeDeclarationSchema()
		if err != nil {
			return applePrompts{}, fmt.Errorf("rendering the declaration schema: %w", err)
		}
		prompts.system = systemPromptFor(ddmProfileDescription, ddmReferences, ddmSchemaDescription, schema, rules, lighterResponseShape)
		prompts.user = userPromptFor(ddmProfileDescription, instructions, nil)
		prompts.systemIsTheSameForEveryRequest = !isGivenTheSupervisionRule
		return prompts, nil
	}

	var names []string
	for _, payloadType := range payloadTypes {
		if !slices.Contains(names, payloadType) && !slices.Contains(alwaysProvidedPayloadEntries, payloadType) &&
			slices.ContainsFunc(schemas.payloads, func(entry appleEntry) bool { return entry.Name == payloadType }) {
			names = append(names, payloadType)
		}
	}
	prompts.payloadTypesProvided = names

	var schema, schemaDescription string
	if len(names) > 0 {
		// Every entry with a name provided, since six payloads share com.apple.MCX.
		var entries []appleEntry
		var allNames []string
		for _, entry := range schemas.payloads {
			if slices.Contains(alwaysProvidedPayloadEntries, entry.Name) || slices.Contains(names, entry.Name) {
				entries = append(entries, entry)
			}
			if !slices.Contains(allNames, entry.Name) {
				allNames = append(allNames, entry.Name)
			}
		}
		slices.Sort(allNames)
		schema = renderAppleEntries(entries, true, true) + "\n\nAll payload types: " + strings.Join(allNames, " ")
		schemaDescription = mobileconfigNarrowedSchemaDescription
	} else {
		var err error
		if schema, err = wholeMobileconfigSchema(); err != nil {
			return applePrompts{}, fmt.Errorf("rendering the payload schema: %w", err)
		}
		schemaDescription = mobileconfigFullSchemaDescription
	}

	// The PPPC and Dock rules are only for a model shown those payload types, or every payload type.
	rules := slices.Clone(mobileconfigRulesBeforePPPC)
	if len(names) == 0 || slices.Contains(names, "com.apple.TCC.configuration-profile-policy") {
		rules = append(rules, mobileconfigRulePPPC)
	}
	if len(names) == 0 || slices.Contains(names, "com.apple.dock") {
		rules = append(rules, mobileconfigRulesDock...)
	}
	rules = append(rules, mobileconfigRulesAfterDock...)
	if isGivenTheSupervisionRule {
		rules = append(rules, appleSupervisionRule("payload type"))
	}
	rules = append(rules, failedAttemptLimitRule("maxFailedAttempts"))
	rules = slices.Concat(sharedRules, rules, fleetRules, mobileconfigFleetRules, deliveryNotesRules)
	prompts.system = systemPromptFor(mobileconfigProfileDescription, mobileconfigReferences, schemaDescription, schema, rules, mobileconfigResponseShape)
	prompts.user = userPromptFor(mobileconfigProfileDescription, instructions, payloadUUIDs)
	prompts.systemIsTheSameForEveryRequest = !isGivenTheSupervisionRule && len(names) == 0
	return prompts, nil
}
