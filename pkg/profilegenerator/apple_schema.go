package profilegenerator

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jstext"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/schema"
)

// appleEntry is a .mobileconfig payload type or a declaration type from Apple's schemas.
type appleEntry struct {
	Name        string
	Title       string
	Description string
	Platforms   []string
	SupportedOS *appleLifecycle
	Keys        []appleKey
	// UserChannelOnly and DeviceChannelOnly are the platforms where Apple installs it on only that channel.
	UserChannelOnly   []string
	DeviceChannelOnly []string
}

// appleKey is a key of a payload type or declaration type.  Values that can be any JSON type stay JSON, since the
// prompt writes them the way JavaScript's String() does.
type appleKey struct {
	Key           string
	Type          string
	Description   string
	Gloss         string
	Required      bool
	Default       *jsjson.Value
	AllowedValues []jsjson.Value
	Min, Max      *jsjson.Value
	// SupportedOS is nil for a key with no lifecycle of its own, which has its nearest ancestor's.
	SupportedOS *appleLifecycle
	Subkeys     []appleKey
}

// appleLifecycle is where something applies and when Apple introduced, deprecated, or removed it, in the schema's
// order of platforms, which the prompt keeps.
type appleLifecycle struct {
	Platforms []platformLifecycle
}

type platformLifecycle struct {
	Platform   string
	Introduced string
	Deprecated string
	Removed    string
	Supervised bool
}

// on is a platform's lifecycle, and whether the schema lists the platform at all.
func (l *appleLifecycle) on(platform string) (platformLifecycle, bool) {
	if l == nil {
		return platformLifecycle{}, false
	}
	for _, p := range l.Platforms {
		if p.Platform == platform {
			return p, true
		}
	}
	return platformLifecycle{}, false
}

// availableOn is the platforms Apple introduced it on.
func (l *appleLifecycle) availableOn() []string {
	if l == nil {
		return nil
	}
	var platforms []string
	for _, p := range l.Platforms {
		if p.Introduced != "" && p.Introduced != "n/a" {
			platforms = append(platforms, p.Platform)
		}
	}
	return platforms
}

// appleSchemas is Apple's .mobileconfig payload manifests and declarations, parsed once.
type appleSchemas struct {
	payloads     []appleEntry
	declarations []appleEntry
}

var loadAppleSchemas = sync.OnceValues(func() (*appleSchemas, error) {
	payloads, err := parseAppleSchema(schema.AppleMobileconfigPayloads())
	if err != nil {
		return nil, fmt.Errorf("reading the Apple payload manifests: %w", err)
	}
	declarations, err := parseAppleSchema(schema.AppleDeclarations())
	if err != nil {
		return nil, fmt.Errorf("reading the Apple declarations: %w", err)
	}
	for i, entry := range payloads {
		for j, key := range entry.Keys {
			if slices.Contains(requiredOnlyInAppleManifest[entry.Name], key.Key) {
				payloads[i].Keys[j].Required = false
			}
			if gloss, ok := glossesForMisleadingNames[entry.Name][key.Key]; ok {
				payloads[i].Keys[j].Gloss = gloss
			}
		}
	}
	return &appleSchemas{payloads: payloads, declarations: declarations}, nil
})

// requiredOnlyInAppleManifest is keys Apple's manifests mark required that a payload works without.  Marked required,
// the model either declines or sets one to a value nobody asked for: macOS enforces askForPassword without a
// moduleName, and naming a module replaces the screen saver the user chose.
var requiredOnlyInAppleManifest = map[string][]string{
	"com.apple.screensaver": {"moduleName"},
}

// glossesForMisleadingNames is what keys do whose names read as something else.  A model shown every payload type sees
// most keys by name alone, and it took this one for the switch that turns off macOS Screen Sharing.
var glossesForMisleadingNames = map[string]map[string]string{
	"com.apple.applicationaccess": {
		"allowRemoteScreenObservation": "If false, Apple's Classroom app can't observe the screen, which it can't when allowScreenShot is false either. It has no effect on macOS Screen Sharing.",
	},
}

// entries is the payload types for a .mobileconfig and the declaration types for a declaration.
func (s *appleSchemas) entries(profileType ProfileType) []appleEntry {
	if profileType == ProfileTypeDDM {
		return s.declarations
	}
	return s.payloads
}

func parseAppleSchema(data []byte) ([]appleEntry, error) {
	file, err := jsjson.Parse(data)
	if err != nil {
		return nil, err
	}
	entriesValue, _ := file.Get("entries")
	entries := make([]appleEntry, 0, len(entriesValue.Items))
	for _, v := range entriesValue.Items {
		keys, _ := v.Get("keys")
		entries = append(entries, appleEntry{
			Name:              stringField(v, "name"),
			Title:             stringField(v, "title"),
			Description:       stringField(v, "description"),
			Platforms:         stringsField(v, "platforms"),
			SupportedOS:       parseLifecycle(v),
			Keys:              parseAppleKeys(keys),
			UserChannelOnly:   stringsField(v, "userChannelOnly"),
			DeviceChannelOnly: stringsField(v, "deviceChannelOnly"),
		})
	}
	return entries, nil
}

func parseAppleKeys(keys jsjson.Value) []appleKey {
	if keys.Kind != jsjson.Array {
		return nil
	}
	parsed := make([]appleKey, 0, len(keys.Items))
	for _, k := range keys.Items {
		subkeys, _ := k.Get("subkeys")
		key := appleKey{
			Key:         stringField(k, "key"),
			Type:        stringField(k, "type"),
			Description: stringField(k, "description"),
			Gloss:       stringField(k, "gloss"),
			SupportedOS: parseLifecycle(k),
			Subkeys:     parseAppleKeys(subkeys),
		}
		if required, ok := k.Get("required"); ok {
			key.Required = isTruthy(required)
		}
		if value, ok := k.Get("default"); ok {
			key.Default = &value
		}
		if value, ok := k.Get("min"); ok {
			key.Min = &value
		}
		if value, ok := k.Get("max"); ok {
			key.Max = &value
		}
		if values, ok := k.Get("allowedValues"); ok {
			key.AllowedValues = values.Items
		}
		parsed = append(parsed, key)
	}
	return parsed
}

func parseLifecycle(v jsjson.Value) *appleLifecycle {
	supportedOS, ok := v.Get("supportedOS")
	if !ok || supportedOS.Kind != jsjson.Object {
		return nil
	}
	lifecycle := &appleLifecycle{}
	for _, platform := range supportedOS.Keys {
		versions := supportedOS.Fields[platform]
		supervised, _ := versions.Get("supervised")
		lifecycle.Platforms = append(lifecycle.Platforms, platformLifecycle{
			Platform:   platform,
			Introduced: stringField(versions, "introduced"),
			Deprecated: stringField(versions, "deprecated"),
			Removed:    stringField(versions, "removed"),
			Supervised: isTruthy(supervised),
		})
	}
	return lifecycle
}

func stringField(v jsjson.Value, key string) string {
	if field, ok := v.Get(key); ok && field.Kind == jsjson.String {
		return field.String
	}
	return ""
}

func stringsField(v jsjson.Value, key string) []string {
	field, _ := v.Get(key)
	var values []string
	for _, item := range field.Items {
		values = append(values, jsjson.ToString(item))
	}
	return values
}

// appleKeyLifecycle is what getAppleSchemaLifecycle returns: whether a payload type or declaration type, and a key
// of it, exist, the key's lifecycle, and its path as the schema spells it.
type appleKeyLifecycle struct {
	Found       bool
	SupportedOS *appleLifecycle
	KeyPath     string
}

// lifecycleOf is a payload type's or declaration type's lifecycle, or one of its keys'.  keyPath is a dotted path from
// the top of the payload, or a bare name found wherever it is, matched without case, since a model writing a path may
// not keep Apple's casing.  Some of Apple's key names contain dots, so the whole path is tried as one key name first.
// With isPathFromTheTop, a bare name only matches a top-level key.
func (s *appleSchemas) lifecycleOf(profileType ProfileType, name, keyPath string, isPathFromTheTop bool) appleKeyLifecycle {
	// Every entry with the name, since six .mobileconfig payload types share com.apple.MCX.
	var entries []appleEntry
	for _, entry := range s.entries(profileType) {
		if strings.EqualFold(entry.Name, name) {
			entries = append(entries, entry)
		}
	}
	if keyPath == "" {
		if len(entries) == 0 {
			return appleKeyLifecycle{}
		}
		return appleKeyLifecycle{Found: true, SupportedOS: entries[0].SupportedOS}
	}

	wholePath := strings.ToLower(keyPath)
	type queued struct {
		key       appleKey
		keyNames  []string
		inherited *appleLifecycle
	}
	// Breadth-first, so a bare name finds the shallowest key with it, and each key carries the lifecycle it inherits.
	findKey := func(isAMatch func(keyNames []string) bool) (keyNames []string, supportedOS *appleLifecycle, found bool) {
		for _, entry := range entries {
			var queue []queued
			for _, key := range entry.Keys {
				queue = append(queue, queued{key: key, keyNames: []string{key.Key}, inherited: entry.SupportedOS})
			}
			for len(queue) > 0 {
				next := queue[0]
				queue = queue[1:]
				lifecycle := next.key.SupportedOS
				if lifecycle == nil {
					lifecycle = next.inherited
				}
				if isAMatch(next.keyNames) {
					return next.keyNames, lifecycle, true
				}
				for _, subkey := range next.key.Subkeys {
					queue = append(queue, queued{key: subkey, keyNames: append(slices.Clone(next.keyNames), subkey.Key), inherited: lifecycle})
				}
			}
		}
		return nil, nil, false
	}
	if keyNames, lifecycle, ok := findKey(func(keyNames []string) bool {
		return (!isPathFromTheTop || len(keyNames) == 1) && strings.ToLower(keyNames[len(keyNames)-1]) == wholePath
	}); ok {
		return appleKeyLifecycle{Found: true, SupportedOS: lifecycle, KeyPath: keyNames[len(keyNames)-1]}
	}
	if strings.Contains(keyPath, ".") {
		if keyNames, lifecycle, ok := findKey(func(keyNames []string) bool {
			return len(keyNames) > 1 && strings.ToLower(strings.Join(keyNames, ".")) == wholePath
		}); ok {
			return appleKeyLifecycle{Found: true, SupportedOS: lifecycle, KeyPath: strings.Join(keyNames, ".")}
		}
	}
	return appleKeyLifecycle{}
}

// iPadOS has no platform of its own in Apple's schemas: its availability is iOS's.  "Mac" is matched case-sensitively
// so that a MAC address is not a Mac.
var applePlatformPatterns = []struct {
	platform string
	patterns []*regexp.Regexp
}{
	{"macOS", compileAll(`(?i)\bmac ?os\b`, `(?i)\bos x\b`, `(?i)\b(?:macbook|imac|mac ?mini|mac ?studio|mac ?pro)s?\b`, `\b[Mm]acs?\b`)},
	{"iOS", compileAll(`(?i)\bi(?:pad)?os\b`, `(?i)\biphones?\b`, `(?i)\bipads?\b`)},
	{"tvOS", compileAll(`(?i)\btv ?os\b`, `(?i)\bapple ?tvs?\b`)},
	{"visionOS", compileAll(`(?i)\bvision ?os\b`, `(?i)\bvision pro\b`)},
	{"watchOS", compileAll(`(?i)\bwatch ?os\b`, `(?i)\bapple watch(?:es)?\b`)},
}

func compileAll(patterns ...string) []*regexp.Regexp {
	compiled := make([]*regexp.Regexp, 0, len(patterns))
	for _, pattern := range patterns {
		compiled = append(compiled, jstext.MustCompileRegexp(pattern))
	}
	return compiled
}

// applePlatformsNamed is the Apple platforms the instructions name.
func applePlatformsNamed(instructions string) []string {
	var named []string
	for _, platform := range applePlatformPatterns {
		if slices.ContainsFunc(platform.patterns, func(pattern *regexp.Regexp) bool { return pattern.MatchString(instructions) }) {
			named = append(named, platform.platform)
		}
	}
	return named
}

// listed is names joined the way a sentence lists them: "a", "a and b", "a, b, and c".
func listed(names []string) string {
	if len(names) <= 2 {
		return strings.Join(names, " and ")
	}
	return strings.Join(names[:len(names)-1], ", ") + ", and " + names[len(names)-1]
}
