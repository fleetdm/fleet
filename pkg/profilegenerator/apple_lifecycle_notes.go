package profilegenerator

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jstext"
)

// appleProfileForNotes is what the lifecycle notes read about a generated Apple profile.
type appleProfileForNotes struct {
	profileType    ProfileType
	profile        string
	platformsNamed []string
	// mobileconfigAlternative is the .mobileconfig keys the router found for a declaration's settings, as
	// "<payload type>/<key>".
	mobileconfigAlternative []string
	// payloads and profileSettings are a .mobileconfig's settings when it was written from them.
	payloads        []jsjson.Value
	profileSettings *jsjson.Value
	deliveryNotes   string
}

var (
	payloadTypeElement = jstext.MustCompileRegexp(`<key>\s*PayloadType\s*</key>\s*<string>[^<]+</string>`)
	payloadTypeValue   = jstext.MustCompileRegexp(`^[\s\S]*<string>\s*|\s*</string>$`)
	keyElement         = regexp.MustCompile(`<key>[^<]+</key>`)
	keyTags            = regexp.MustCompile(`</?key>`)
	mentionsSupervised = regexp.MustCompile(`(?i)\bsupervis`)
	settingsSuffix     = regexp.MustCompile(`\.settings$`)
	notLowerAlphaNum   = regexp.MustCompile(`[^a-z0-9]`)
)

// lifecycleNotes are notes on what an Apple profile uses that Apple deprecated or removed, or that only works on
// supervised devices, on the platforms the instructions name, and the newer OS a declaration needs than the
// .mobileconfig it was chosen over.
func lifecycleNotes(schemas *appleSchemas, p appleProfileForNotes) []string {
	// Keys are known by their full paths for a declaration and for a .mobileconfig written from settings; only a
	// property list the model wrote itself has to be read for bare key names.
	keysAreFullPaths := p.profileType == ProfileTypeDDM || p.payloads != nil
	lifecycleOf := func(name, keyPath string) appleKeyLifecycle {
		return schemas.lifecycleOf(p.profileType, name, keyPath, keysAreFullPaths)
	}
	reportOn := func(lifecycle *appleLifecycle) []string {
		available := lifecycle.availableOn()
		if len(p.platformsNamed) == 0 {
			return available
		}
		return slices.DeleteFunc(available, func(platform string) bool { return !slices.Contains(p.platformsNamed, platform) })
	}

	// What the profile uses, by the payload type or declaration type it is in.
	var typeNames []string
	keyNamesByTypeName := map[string][]string{}
	addKeyNames := func(typeName string, keyNames ...string) {
		if _, ok := keyNamesByTypeName[typeName]; !ok {
			typeNames = append(typeNames, typeName)
		}
		keyNamesByTypeName[typeName] = uniqueStrings(append(keyNamesByTypeName[typeName], keyNames...))
	}
	switch {
	case p.profileType == ProfileTypeMobileconfig && p.payloads != nil:
		for _, payload := range p.payloads {
			if payloadType := field(payload, "payloadType"); payloadType.Kind == jsjson.String {
				addKeyNames(payloadType.String, keyPathsIn(field(payload, "settings"), nil)...)
			}
		}
		if p.profileSettings != nil && p.profileSettings.Kind == jsjson.Object && len(p.profileSettings.Keys) > 0 {
			if _, ok := keyNamesByTypeName["TopLevel"]; !ok {
				typeNames = append(typeNames, "TopLevel")
			}
			keyNamesByTypeName["TopLevel"] = keyPathsIn(*p.profileSettings, nil)
		}
	case p.profileType == ProfileTypeMobileconfig:
		var keyNames []string
		for _, match := range keyElement.FindAllString(p.profile, -1) {
			keyNames = append(keyNames, jstext.Trim(keyTags.ReplaceAllString(match, "")))
		}
		keyNames = uniqueStrings(keyNames)
		var payloadTypes []string
		for _, match := range payloadTypeElement.FindAllString(p.profile, -1) {
			payloadTypes = append(payloadTypes, payloadTypeValue.ReplaceAllString(match, ""))
		}
		for _, typeName := range uniqueStrings(payloadTypes) {
			if typeName != "Configuration" {
				addKeyNames(typeName, keyNames...)
			}
		}
	default:
		declaration, err := jsjson.Parse([]byte(p.profile))
		if err != nil {
			return nil
		}
		addKeyNames(jsjson.ToString(field(declaration, "Type")), keyPathsIn(field(declaration, "Payload"), nil)...)
	}

	// Everything deprecated, removed, or only for supervised devices on a platform being reported on.  A key is only
	// reported where that differs from its payload type, since a payload type that is removed takes its keys with it.
	type retirement struct{ name, platform, deprecated, removed string }
	type supervision struct{ name, platform string }
	var retirements []retirement
	var supervisedOnly []supervision
	var minimumPlatforms []string
	minimumVersionByPlatform := map[string]string{}
	raiseMinimum := func(platform, version string) {
		if _, ok := minimumVersionByPlatform[platform]; !ok {
			minimumPlatforms = append(minimumPlatforms, platform)
		}
		minimumVersionByPlatform[platform] = latestVersion(minimumVersionByPlatform[platform], version)
	}
	for _, typeName := range jsjson.KeyOrder(typeNames) {
		typeLifecycle := lifecycleOf(typeName, "")
		if !typeLifecycle.Found {
			continue // A preference domain with no manifest, or a third-party one: nothing is known about it.
		}
		platforms := reportOn(typeLifecycle.SupportedOS)
		for _, platform := range platforms {
			versions, _ := typeLifecycle.SupportedOS.on(platform)
			retirements = append(retirements, retirement{typeName, platform, versions.Deprecated, versions.Removed})
			if versions.Supervised {
				supervisedOnly = append(supervisedOnly, supervision{typeName, platform})
			}
			raiseMinimum(platform, versions.Introduced)
		}
		for _, keyName := range keyNamesByTypeName[typeName] {
			keyLifecycle := lifecycleOf(typeName, keyName)
			if !keyLifecycle.Found {
				continue
			}
			for _, platform := range platforms {
				versions, _ := keyLifecycle.SupportedOS.on(platform)
				typeVersions, _ := typeLifecycle.SupportedOS.on(platform)
				// Only what the key adds: when the payload type is removed, its own note covers every key in it.
				var deprecated, removed string
				if versions.Deprecated != typeVersions.Deprecated {
					deprecated = versions.Deprecated
				}
				if versions.Removed != typeVersions.Removed {
					removed = versions.Removed
				}
				if typeVersions.Removed == "" && (deprecated != "" || removed != "") {
					retirements = append(retirements, retirement{keyName, platform, deprecated, removed})
				}
				if versions.Introduced != "" && versions.Introduced != "n/a" {
					raiseMinimum(platform, versions.Introduced)
					// Not again for the keys nested in one already named.
					isInsideOneAlreadyNamed := slices.ContainsFunc(supervisedOnly, func(s supervision) bool {
						return s.platform == platform && strings.HasPrefix(keyName, s.name+".")
					})
					if versions.Supervised && !typeVersions.Supervised && !isInsideOneAlreadyNamed {
						supervisedOnly = append(supervisedOnly, supervision{keyName, platform})
					}
				}
			}
		}
	}

	var notes []string
	// One sentence per OS version, naming everything that version retires, with the platforms that retire the same
	// things in the same version run together ("iOS and macOS 27.0").  Removed outranks deprecated: something that has
	// stopped working doesn't also need to be called deprecated.
	type sentence struct {
		names []string
		where string
	}
	sentencesFor := func(ofOneKind []retirement, versionOf func(retirement) string) []sentence {
		var platformAndVersions []string
		byPlatformAndVersion := map[string][]retirement{}
		for _, r := range ofOneKind {
			key := r.platform + " " + versionOf(r)
			if _, ok := byPlatformAndVersion[key]; !ok {
				platformAndVersions = append(platformAndVersions, key)
			}
			byPlatformAndVersion[key] = append(byPlatformAndVersion[key], r)
		}
		type group struct {
			version   string
			names     []string
			platforms []string
		}
		var groups []*group
		for _, key := range jsjson.KeyOrder(platformAndVersions) {
			here := byPlatformAndVersion[key]
			var names []string
			for _, r := range here {
				names = append(names, r.name)
			}
			names = uniqueStrings(names)
			version := versionOf(here[0])
			i := slices.IndexFunc(groups, func(g *group) bool { return g.version == version && slices.Equal(g.names, names) })
			if i == -1 {
				groups = append(groups, &group{version: version, names: names})
				i = len(groups) - 1
			}
			groups[i].platforms = append(groups[i].platforms, here[0].platform)
		}
		sentences := make([]sentence, 0, len(groups))
		for _, g := range groups {
			sentences = append(sentences, sentence{names: g.names, where: listed(g.platforms) + " " + g.version})
		}
		return sentences
	}
	var removed, deprecated []retirement
	for _, r := range retirements {
		switch {
		case r.removed != "":
			removed = append(removed, r)
		case r.deprecated != "":
			deprecated = append(deprecated, r)
		}
	}
	for _, s := range sentencesFor(removed, func(r retirement) string { return r.removed }) {
		verb := "stops"
		if len(s.names) > 1 {
			verb = "stop"
		}
		notes = append(notes, fmt.Sprintf("%s %s working in %s.", listed(s.names), verb, s.where))
	}
	for _, s := range sentencesFor(deprecated, func(r retirement) string { return r.deprecated }) {
		works := "it still works"
		if len(s.names) > 1 {
			works = "they still work"
		}
		notes = append(notes, fmt.Sprintf("Apple deprecated %s in %s; %s for now.", listed(s.names), s.where, works))
	}

	// The model sees the same `supervised` marks and often says this itself, so what its notes already cover is left
	// out.  A sentence about supervision that names none of these covers them all; one that names some covers only
	// those.
	if mentionsSupervised.MatchString(p.deliveryNotes) {
		squashed := func(text string) string { return notLowerAlphaNum.ReplaceAllString(strings.ToLower(text), "") }
		isNamedInTheNotes := func(name string) bool {
			segments := strings.Split(settingsSuffix.ReplaceAllString(name, ""), ".")
			shortName := segments[len(segments)-1]
			for _, prefix := range []string{"allow", "force"} {
				if rest, ok := strings.CutPrefix(shortName, prefix); ok && rest != "" && rest[0] >= 'A' && rest[0] <= 'Z' {
					shortName = rest
					break
				}
			}
			return strings.Contains(squashed(p.deliveryNotes), squashed(shortName))
		}
		var names []string
		for _, s := range supervisedOnly {
			names = append(names, s.name)
		}
		namesInTheNotes := slices.DeleteFunc(uniqueStrings(names), func(name string) bool { return !isNamedInTheNotes(name) })
		if len(namesInTheNotes) == 0 {
			supervisedOnly = nil
		} else {
			supervisedOnly = slices.DeleteFunc(supervisedOnly, func(s supervision) bool { return slices.Contains(namesInTheNotes, s.name) })
		}
	}

	// One sentence per set of platforms, with the names that need supervision on the same ones run together.
	var supervisedNames []string
	platformsByName := map[string][]string{}
	for _, s := range supervisedOnly {
		if _, ok := platformsByName[s.name]; !ok {
			supervisedNames = append(supervisedNames, s.name)
		}
		platformsByName[s.name] = uniqueStrings(append(platformsByName[s.name], s.platform))
	}
	var platformSets []string
	namesByPlatforms := map[string][]string{}
	for _, name := range jsjson.KeyOrder(supervisedNames) {
		key := strings.Join(platformsByName[name], ",")
		if _, ok := namesByPlatforms[key]; !ok {
			platformSets = append(platformSets, key)
		}
		namesByPlatforms[key] = append(namesByPlatforms[key], name)
	}
	for _, key := range jsjson.KeyOrder(platformSets) {
		names := namesByPlatforms[key]
		works := "works"
		if len(names) > 1 {
			works = "work"
		}
		notes = append(notes, fmt.Sprintf("%s only %s on supervised %s devices.", listed(names), works, listed(platformsByName[names[0]]))) //nolint:nilaway // Every key has a name appended above.
	}

	// A declaration only gets a minimum OS when the .mobileconfig it was chosen over would have worked on an older one
	// -- otherwise the minimum is no news.
	if p.profileType == ProfileTypeDDM && len(p.mobileconfigAlternative) > 0 {
		alternativeMinimumByPlatform := map[string]string{}
		for _, alternative := range p.mobileconfigAlternative {
			payloadType, keyName, _ := strings.Cut(alternative, "/")
			keyName, _, _ = strings.Cut(keyName, "/")
			lifecycle := schemas.lifecycleOf(ProfileTypeMobileconfig, payloadType, keyName, false)
			if lifecycle.SupportedOS == nil {
				continue
			}
			for _, platform := range lifecycle.SupportedOS.Platforms {
				if platform.Introduced != "" && platform.Introduced != "n/a" {
					alternativeMinimumByPlatform[platform.Platform] = latestVersion(alternativeMinimumByPlatform[platform.Platform], platform.Introduced)
				}
			}
		}
		var newer []string
		for _, platform := range jsjson.KeyOrder(minimumPlatforms) {
			alternative := alternativeMinimumByPlatform[platform]
			if alternative != "" && latestVersion(minimumVersionByPlatform[platform], alternative) != alternative {
				newer = append(newer, platform+" "+minimumVersionByPlatform[platform])
			}
		}
		if len(newer) > 0 {
			notes = append(notes, fmt.Sprintf("This declaration needs %s or later.", listed(newer)))
		}
	}
	return notes
}

// keyPathsIn is every key in some settings, as a dotted path from the top.  Arrays are not followed: their items are
// not named in the schema the way a dictionary's keys are.
func keyPathsIn(value jsjson.Value, pathSoFar []string) []string {
	if value.Kind != jsjson.Object {
		return nil
	}
	var paths []string
	for _, key := range value.OrderedKeys() {
		keyPath := append(slices.Clone(pathSoFar), key)
		paths = append(paths, strings.Join(keyPath, "."))
		paths = append(paths, keyPathsIn(value.Fields[key], keyPath)...)
	}
	return paths
}

// latestVersion is the later of two dotted version numbers, ignoring a missing one, and the first when they're equal.
func latestVersion(versions ...string) string {
	parts := func(version string) []float64 {
		var numbers []float64
		for part := range strings.SplitSeq(version, ".") {
			// (n || 0) in JavaScript: only NaN becomes 0.
			n := jstext.Number(part)
			if math.IsNaN(n) {
				n = 0
			}
			numbers = append(numbers, n)
		}
		return numbers
	}
	var latest string
	for _, version := range versions {
		if version == "" {
			continue
		}
		if latest == "" {
			latest = version
			continue
		}
		a, b := parts(latest), parts(version)
		for i := range max(len(a), len(b)) {
			var x, y float64
			if i < len(a) {
				x = a[i]
			}
			if i < len(b) {
				y = b[i]
			}
			if x != y {
				if y > x {
					latest = version
				}
				break
			}
		}
	}
	return latest
}
