package profilegenerator

import (
	"cmp"
	"context"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jstext"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
)

// appleRouterTimeout is how long the router's answer is waited for.  It sits in front of the generation, inside the same
// 10-second budget, so a slower answer is given up on and the request is generated the way an unrouted one always was.
// A var so tests don't wait 5 seconds.
var appleRouterTimeout = 5 * time.Second

// AppleRoute is how an Apple request was routed: to a declaration or a .mobileconfig, or declined because it needs more
// than one profile.  The format is chosen in code, from Apple's lifecycle data, once the router model has mapped each
// setting the request asks for to the declaration key and the .mobileconfig key that do it.
type AppleRoute struct {
	// ProfileType is empty when the request was declined.
	ProfileType ProfileType
	Declined    bool
	// Reason is why a declined request can't be one profile.
	Reason string
	// DecidedBecause is why the format was chosen from the router model's mapping, for an eval's failure message.
	DecidedBecause string
	Settings       []RoutedSetting
	PlatformsNamed []string
	// MobileconfigAlternative is the .mobileconfig keys the settings mapped to, as "<payload type>/<key>", so a
	// declaration's notes can say where the .mobileconfig would have worked on an older OS.
	MobileconfigAlternative []string
	// ApplePayloadTypes is the payload types a .mobileconfig is shown in detail, empty for the whole schema.
	ApplePayloadTypes []string
	Duration          time.Duration

	// routerErr is why the router didn't answer, when the route is the fallback.  Generation falls back; RouteApple,
	// which exists to test the router, reports it.
	routerErr error
}

// RoutedSetting is one setting the request asks for, and the key in each format that does it, when there is one.
type RoutedSetting struct {
	Setting     string
	Declaration *RoutedKey
	Payload     *RoutedKey
}

// RoutedKey is a key the router named, validated against Apple's schema and spelled the schema's way.
type RoutedKey struct {
	TypeName  string
	KeyPath   string
	lifecycle *appleLifecycle
}

var (
	installsFromAURLOrFile         = regexp.MustCompile(`(?i)(https?://|\.mobileconfig\b)`)
	routerSentenceEnd              = jstext.MustCompileRegexp(`\s+\S*$`)
	numberWords                    = []string{"zero", "one", "two", "three", "four", "five", "six"}
	payloadTypesThatAreNotPayloads = alwaysProvidedPayloadEntries
)

// appleRouterSystemPrompt is the router's system prompt: every declaration type with each key's values and the first
// sentence of what it does, then every payload type's keys.  Given names alone, the router mapped settings no
// declaration has onto unrelated keys that existed, and split "read but not write" into two settings because it could
// not see that one value (ReadOnly) does both.  Only the declarations get this: which declaration a setting maps to is
// what decides the format.
var appleRouterSystemPrompt = sync.OnceValues(func() (string, error) {
	schemas, err := loadAppleSchemas()
	if err != nil {
		return "", err
	}
	var declarations, notSettings []string
	for _, entry := range schemas.declarations {
		i := slices.IndexFunc(declarationTypesThatAreNotSettings, func(t struct{ name, does string }) bool { return t.name == entry.Name })
		if i == -1 {
			declarations = append(declarations, routerDeclarationLine(entry))
			continue
		}
		keyNames := make([]string, 0, len(entry.Keys))
		for _, key := range entry.Keys {
			keyNames = append(keyNames, key.Key)
		}
		notSettings = append(notSettings, entry.Name+": "+declarationTypesThatAreNotSettings[i].does+".  Keys: "+strings.Join(keyNames, " "))
	}
	// The same index the .mobileconfig payload type lookup reads.
	var payloads []string
	for _, entry := range schemas.payloads {
		if slices.Contains(payloadTypesThatAreNotPayloads, entry.Name) {
			continue
		}
		keyNames := make([]string, 0, len(entry.Keys))
		for _, key := range entry.Keys {
			keyNames = append(keyNames, key.Key)
		}
		payloads = append(payloads, entry.Name+" ("+titleAndPlatforms(entry)+"): "+entry.Description+" Keys: "+strings.Join(keyNames, " "))
	}
	return renderPrompt("apple-router.tmpl", map[string]string{
		"Declarations": strings.Join(declarations, "\n"),
		"NotSettings":  strings.Join(notSettings, "\n"),
		"Payloads":     strings.Join(payloads, "\n"),
	}), nil
})

func titleAndPlatforms(entry appleEntry) string {
	return joinNonEmpty("; ", append([]string{entry.Title}, entry.Platforms...)...)
}

func routerDeclarationLine(entry appleEntry) string {
	keyLines := make([]string, 0, len(entry.Keys))
	for _, key := range entry.Keys {
		keyLines = append(keyLines, "    "+keyWithItsValues(key, entry.SupportedOS)+"  "+routerFirstSentence(cmp.Or(key.Gloss, key.Description)))
	}
	return entry.Name + " (" + titleAndPlatforms(entry) + "): " + entry.Description + "\n" + strings.Join(keyLines, "\n")
}

// keyWithItsValues is a declaration key with the values it takes and its subkeys.  A key that exists on fewer platforms
// than its declaration is marked with the ones it does: without that, a request about Macs was mapped onto
// Deferrals.CombinedPeriodInDays, which macOS does not have.
func keyWithItsValues(key appleKey, inherited *appleLifecycle) string {
	lifecycle := key.SupportedOS
	if lifecycle == nil {
		lifecycle = inherited
	}
	platformNames := lifecycle.availableOn()
	var onlyOn, values, subkeys string
	if key.SupportedOS != nil && len(platformNames) > 0 && len(platformNames) < len(inherited.availableOn()) {
		onlyOn = "[only " + strings.Join(platformNames, ", ") + "]"
	}
	if len(key.AllowedValues) > 0 {
		values = "(" + joinedValues(key.AllowedValues, "|") + ")"
	}
	if len(key.Subkeys) > 0 && dictionaryType.MatchString(key.Type) {
		rendered := make([]string, 0, len(key.Subkeys))
		for _, subkey := range key.Subkeys {
			rendered = append(rendered, keyWithItsValues(subkey, lifecycle))
		}
		subkeys = "{" + strings.Join(rendered, ", ") + "}"
	}
	return key.Key + onlyOn + values + subkeys
}

// routerFirstSentence is text up to the first whitespace after a period, cut at a word boundary to about 140
// characters.
func routerFirstSentence(text string) string {
	sentence := text
	previous := rune(-1)
	for i, r := range text {
		if previous == '.' && jstext.IsSpace(r) {
			sentence = text[:i]
			break
		}
		previous = r
	}
	if jstext.Len(sentence) > 140 {
		return routerSentenceEnd.ReplaceAllString(jstext.Slice(sentence, 140), "") + "…"
	}
	return sentence
}

// lastJSONObjectIn is the last JSON object in a model's answer.  With thinking off, the router sometimes answers, notices
// a mistake, and writes "Corrected output:" and a second answer after the first.  The second is the one it means, and
// parsing the whole reply as JSON throws both away.
func lastJSONObjectIn(text string) (jsjson.Value, bool) {
	var objects []string
	depth, start, inString := 0, 0, false
	for i := 0; i < len(text); i++ {
		c := text[i]
		if inString {
			switch c {
			case '\\':
				i++
			case '"':
				inString = false
			}
			continue
		}
		switch {
		case c == '"':
			inString = true
		case c == '{':
			if depth == 0 {
				start = i
			}
			depth++
		case c == '}' && depth > 0:
			depth--
			if depth == 0 {
				objects = append(objects, text[start:i+1])
			}
		}
	}
	for _, candidate := range slices.Backward(objects) {
		if object, err := jsjson.Parse([]byte(candidate)); err == nil {
			return object, true
		}
	}
	return jsjson.Value{}, false
}

// RouteApple routes an Apple request without generating it, for an eval of the router alone.
func (g *Generator) RouteApple(ctx context.Context, instructions string) (*AppleRoute, error) {
	if err := checkInstructions(ctx, instructions); err != nil {
		return nil, err
	}
	schemas, err := loadAppleSchemas()
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "reading the Apple schemas")
	}
	route, err := g.routeApple(ctx, schemas, instructions)
	if err != nil {
		return nil, err
	}
	if route.routerErr != nil {
		return nil, route.routerErr
	}
	return route, nil
}

// routeApple decides whether an Apple request is a declaration or a .mobileconfig, or can't be one profile at all.  A
// router that fails or is slow leaves the request a .mobileconfig shown the whole schema, which every request got
// before routing existed.
func (g *Generator) routeApple(ctx context.Context, schemas *appleSchemas, instructions string) (*AppleRoute, error) {
	startedAt := time.Now()
	system, err := appleRouterSystemPrompt()
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building the Apple router prompt")
	}
	routerTimeout := g.deadline(appleRouterTimeout)
	routerCtx, cancel := context.WithTimeout(ctx, routerTimeout)
	defer cancel()
	settings := g.models.AppleRouter
	resp, err := g.client.Prompt(routerCtx, llm.Request{
		Model:              settings.Model,
		Effort:             settings.Effort,
		DisableThinking:    settings.DisableThinking,
		CachedSystemPrompt: system,
		Prompt:             renderPrompt("apple-router-prompt.tmpl", map[string]string{"Instructions": instructions}),
		TextAnswer:         true,
	})
	var mapping jsjson.Value
	switch {
	case err != nil && ctx.Err() != nil:
		// The request is over, so a fallback would only start a generation that can't finish.
		return nil, ctxerr.Wrap(ctx, err, "routing an Apple configuration profile request")
	case err != nil && errors.Is(routerCtx.Err(), context.DeadlineExceeded):
		g.logger.WarnContext(ctx, "routing an Apple configuration profile request took too long, so it is generated as a .mobileconfig from the full schema", "timeout", routerTimeout)
		err = ctxerr.Wrapf(ctx, err, "routing an Apple configuration profile request took longer than %s", routerTimeout)
	case err != nil:
		g.logger.WarnContext(ctx, "routing an Apple configuration profile request failed, so it is generated as a .mobileconfig from the full schema", "err", err)
		err = ctxerr.Wrap(ctx, err, "routing an Apple configuration profile request")
	default:
		mapping, _ = lastJSONObjectIn(resp.Text)
	}
	route := decideAppleRoute(schemas, instructions, mapping)
	route.Duration = time.Since(startedAt)
	route.routerErr = err
	return route, nil
}

// decideAppleRoute chooses the format from the router model's mapping: a declaration when one declaration type covers
// everything, a .mobileconfig otherwise, and a decline when a setting only a declaration can enforce -- it has no
// .mobileconfig key, or Apple has removed the one it had -- would otherwise have to go in that .mobileconfig.
func decideAppleRoute(schemas *appleSchemas, instructions string, mapping jsjson.Value) *AppleRoute {
	route := &AppleRoute{PlatformsNamed: applePlatformsNamed(instructions)}

	if settings := field(mapping, "settings"); settings.Kind == jsjson.Array {
		for _, setting := range settings.Items {
			if setting.Kind != jsjson.Object && setting.Kind != jsjson.Array {
				continue
			}
			name := ""
			if value := field(setting, "setting"); isTruthy(value) {
				name = jsjson.ToString(value)
			}
			route.Settings = append(route.Settings, RoutedSetting{
				Setting:     name,
				Declaration: validatedRoutedKey(schemas, ProfileTypeDDM, field(setting, "declaration")),
				Payload:     validatedRoutedKey(schemas, ProfileTypeMobileconfig, field(setting, "payload")),
			})
		}
	}
	var payloadTypes []string
	if named := field(mapping, "payloadTypes"); named.Kind == jsjson.Array {
		for _, payloadType := range named.Items {
			name := strings.ToLower(jstext.Trim(strings.SplitN(jsjson.ToString(payloadType), " (", 2)[0]))
			i := slices.IndexFunc(schemas.payloads, func(entry appleEntry) bool { return strings.ToLower(entry.Name) == name })
			if i != -1 && !slices.Contains(payloadTypesThatAreNotPayloads, schemas.payloads[i].Name) {
				payloadTypes = append(payloadTypes, schemas.payloads[i].Name)
			}
		}
	}
	for _, setting := range route.Settings {
		if setting.Payload != nil {
			payloadTypes = append(payloadTypes, setting.Payload.TypeName)
			route.MobileconfigAlternative = append(route.MobileconfigAlternative, setting.Payload.TypeName+"/"+setting.Payload.KeyPath)
		}
	}
	payloadTypes = uniqueStrings(payloadTypes)

	// Nothing mapped: a third-party application's settings, or a request the router could not read.
	if !slices.ContainsFunc(route.Settings, func(s RoutedSetting) bool { return s.Declaration != nil || s.Payload != nil }) {
		route.ProfileType, route.DecidedBecause = ProfileTypeMobileconfig, "nothing mapped to a known key"
		return route
	}

	isUsable := func(declaration *RoutedKey) bool {
		return declaration != nil && isADeclarationTypeThatCanBeUsed(schemas, declaration, instructions, route.PlatformsNamed)
	}
	var declarationTypeNames []string
	for _, setting := range route.Settings {
		if setting.Declaration != nil {
			declarationTypeNames = append(declarationTypeNames, setting.Declaration.TypeName)
		}
	}
	declarationTypeNames = uniqueStrings(declarationTypeNames)
	everySettingHasAUsableDeclaration := !slices.ContainsFunc(route.Settings, func(s RoutedSetting) bool { return !isUsable(s.Declaration) })
	if everySettingHasAUsableDeclaration && len(declarationTypeNames) == 1 {
		route.ProfileType, route.DecidedBecause = ProfileTypeDDM, "one declaration type covers every setting: "+declarationTypeNames[0]
		return route
	}

	// From here on the profile is a .mobileconfig, which can't hold a setting only a declaration can enforce.  Such a
	// setting needs a declaration of its own, so the request is more than one profile.
	var onlyADeclaration, forTheMobileconfig []RoutedSetting
	for _, setting := range route.Settings {
		if isUsable(setting.Declaration) && (setting.Payload == nil || isRemovedOnAPlatformThatMatters(setting.Payload.lifecycle, route.PlatformsNamed)) {
			onlyADeclaration = append(onlyADeclaration, setting)
		} else {
			forTheMobileconfig = append(forTheMobileconfig, setting)
		}
	}
	if len(onlyADeclaration) > 0 {
		route.Declined = true
		route.Reason = reasonItNeedsMoreThanOneProfile(onlyADeclaration, forTheMobileconfig)
		route.DecidedBecause = "a setting only a declaration can enforce cannot go in the profile the rest need"
		if slices.ContainsFunc(onlyADeclaration, func(s RoutedSetting) bool { return s.Payload != nil }) {
			route.DecidedBecause = "a setting a declaration covers would need a removed .mobileconfig key"
		}
		return route
	}

	route.ProfileType = ProfileTypeMobileconfig
	route.ApplePayloadTypes = payloadTypesToProvide(schemas, route.Settings, payloadTypes)
	route.DecidedBecause = "not every setting has a declaration that can be used"
	if len(declarationTypeNames) > 1 {
		route.DecidedBecause = "more than one declaration type would be needed"
	}
	return route
}

// payloadTypesToProvide is the payload types a .mobileconfig is generated from.  When every setting has a key, those
// keys' payload types are enough, and any other payload type the router named only offers the model a key other than
// the one the router found, unless one of those payload types refers to another by its UUID, as a per-app VPN mapping
// does to its VPN: only the router's list names that companion.  The certificate payload types come too when one of the
// payload types refers to a certificate, since no setting maps to them.
//
// When a setting has no key, the router named payload types for it, and Restrictions and Software Update are added
// too: they hold keys whose payload type's name sounds unrelated to the request.
func payloadTypesToProvide(schemas *appleSchemas, settings []RoutedSetting, named []string) []string {
	var payloadTypes []string
	if slices.ContainsFunc(settings, func(s RoutedSetting) bool { return s.Payload == nil }) {
		payloadTypes = slices.Concat(named, []string{"com.apple.applicationaccess", "com.apple.SoftwareUpdate"})
	} else {
		for _, setting := range settings {
			payloadTypes = append(payloadTypes, setting.Payload.TypeName)
		}
		if anyPayloadTypeHasAKey(schemas, payloadTypes, refersToAnotherPayload) {
			payloadTypes = append(payloadTypes, named...)
		}
	}
	if anyPayloadTypeHasAKey(schemas, payloadTypes, refersToACertificate) {
		payloadTypes = append(payloadTypes, certificatePayloadTypes...)
	}
	return uniqueStrings(payloadTypes)
}

// certificatePayloadTypes leaves out PKCS #12, an identity, which Fleet installs through its certificate authority
// integrations instead.
var (
	certificatePayloadTypes = []string{"com.apple.security.pem", "com.apple.security.pkcs1", "com.apple.security.root"}
	certificateReference    = regexp.MustCompile(`(?i)cert.*uuid`)
)

func anyPayloadTypeHasAKey(schemas *appleSchemas, payloadTypes []string, matches func(key string) bool) bool {
	return slices.ContainsFunc(schemas.entries(ProfileTypeMobileconfig), func(entry appleEntry) bool {
		return slices.Contains(payloadTypes, entry.Name) && hasAKey(entry.Keys, matches)
	})
}

func hasAKey(keys []appleKey, matches func(key string) bool) bool {
	return slices.ContainsFunc(keys, func(key appleKey) bool {
		return matches(key.Key) || hasAKey(key.Subkeys, matches)
	})
}

func refersToACertificate(key string) bool {
	return certificateReference.MatchString(key)
}

// refersToAnotherPayload is whether a key holds another payload's UUID, such as VPNUUID or RelayUUID.
func refersToAnotherPayload(key string) bool {
	return strings.HasSuffix(key, "UUID") && key != "PayloadUUID" && !refersToACertificate(key)
}

func reasonItNeedsMoreThanOneProfile(onlyADeclaration, forTheMobileconfig []RoutedSetting) string {
	var keyWasRemoved, withNoKey []RoutedSetting
	declarationTypes := map[string]bool{}
	for _, setting := range onlyADeclaration {
		declarationTypes[setting.Declaration.TypeName] = true
		if setting.Payload != nil {
			keyWasRemoved = append(keyWasRemoved, setting)
		} else {
			withNoKey = append(withNoKey, setting)
		}
	}
	numberOfProfiles := len(declarationTypes)
	if len(forTheMobileconfig) > 0 {
		numberOfProfiles++
	}
	count := strconv.Itoa(numberOfProfiles)
	if numberOfProfiles < len(numberWords) {
		count = numberWords[numberOfProfiles]
	}
	profiles := "profiles"
	if numberOfProfiles == 1 {
		profiles = "profile"
	}
	quoted := func(settings []RoutedSetting) string {
		names := make([]string, 0, len(settings))
		for _, setting := range settings {
			names = append(names, `"`+setting.Setting+`"`)
		}
		return listed(names)
	}
	needs := func(settings []RoutedSetting) string {
		if len(settings) == 1 {
			return "needs"
		}
		return "need"
	}

	sentences := []string{"This request needs " + count + " " + profiles + "."}
	var removed []string
	for _, setting := range keyWasRemoved {
		removed = append(removed, `"`+setting.Setting+`" is only enforced on current OS versions by the `+setting.Declaration.TypeName+` declaration, since Apple removed the .mobileconfig key for it (`+setting.Payload.KeyPath+`).`)
	}
	sentences = append(sentences, strings.Join(removed, "  "))
	// Grouped by declaration type, in the order the types first appear.
	var typeNames []string
	byType := map[string][]RoutedSetting{}
	for _, setting := range withNoKey {
		if _, ok := byType[setting.Declaration.TypeName]; !ok {
			typeNames = append(typeNames, setting.Declaration.TypeName)
		}
		byType[setting.Declaration.TypeName] = append(byType[setting.Declaration.TypeName], setting)
	}
	var withNoKeySentences []string
	for _, typeName := range typeNames {
		withNoKeySentences = append(withNoKeySentences, quoted(byType[typeName])+" "+needs(byType[typeName])+" the "+typeName+" declaration.")
	}
	sentences = append(sentences, strings.Join(withNoKeySentences, "  "))
	if len(forTheMobileconfig) > 0 {
		sentences = append(sentences, quoted(forTheMobileconfig)+" "+needs(forTheMobileconfig)+" a .mobileconfig.")
	}
	sentences = append(sentences, "Ask for each separately.")
	return joinNonEmpty("  ", sentences...)
}

// validatedRoutedKey is a "<type>/<key path>" the router named, checked against the schema rather than trusted, the way
// the lookups' answers are: a path that doesn't exist is dropped, and one written in the wrong case is rewritten in the
// schema's.
func validatedRoutedKey(schemas *appleSchemas, profileType ProfileType, typeAndKey jsjson.Value) *RoutedKey {
	if typeAndKey.Kind != jsjson.String {
		return nil
	}
	typeName, keyPath, ok := strings.Cut(typeAndKey.String, "/")
	typeName, keyPath = jstext.Trim(typeName), jstext.Trim(keyPath)
	if !ok || typeName == "" || keyPath == "" {
		return nil
	}
	lifecycle := schemas.lifecycleOf(profileType, typeName, keyPath, false)
	if !lifecycle.Found {
		return nil
	}
	entries := schemas.entries(profileType)
	i := slices.IndexFunc(entries, func(entry appleEntry) bool { return strings.EqualFold(entry.Name, typeName) })
	if i == -1 {
		return nil
	}
	return &RoutedKey{TypeName: entries[i].Name, KeyPath: lifecycle.KeyPath, lifecycle: lifecycle.SupportedOS}
}

func isAvailableOn(lifecycle *appleLifecycle, platform string) bool {
	versions, ok := lifecycle.on(platform)
	return ok && versions.Introduced != "" && versions.Introduced != "n/a"
}

func isAvailableOnEveryPlatformNamed(lifecycle *appleLifecycle, platformsNamed []string) bool {
	if len(platformsNamed) == 0 {
		return len(lifecycle.availableOn()) > 0
	}
	return !slices.ContainsFunc(platformsNamed, func(platform string) bool { return !isAvailableOn(lifecycle, platform) })
}

func isRemovedOnAPlatformThatMatters(lifecycle *appleLifecycle, platformsNamed []string) bool {
	platforms := platformsNamed
	if len(platforms) == 0 {
		platforms = lifecycle.availableOn()
	}
	return slices.ContainsFunc(platforms, func(platform string) bool {
		versions, _ := lifecycle.on(platform)
		return versions.Removed != ""
	})
}

// isADeclarationTypeThatCanBeUsed is whether a setting's declaration can be the profile.  Fleet resolves an asset
// reference to an asset already uploaded to it, and a generated profile has no asset to point at, so a declaration that
// needs one can't be delivered from a single file, whether the setting is the reference itself or the declaration type
// requires one alongside it.
func isADeclarationTypeThatCanBeUsed(schemas *appleSchemas, declaration *RoutedKey, instructions string, platformsNamed []string) bool {
	isNotASetting := slices.ContainsFunc(declarationTypesThatAreNotSettings, func(t struct{ name, does string }) bool { return t.name == declaration.TypeName })
	if isNotASetting && !installsFromAURLOrFile.MatchString(instructions) {
		return false
	}
	if assetReference.MatchString(declaration.KeyPath) || requiresAnAsset(schemas, declaration.TypeName) {
		return false
	}
	return isAvailableOnEveryPlatformNamed(declaration.lifecycle, platformsNamed)
}

// requiresAnAsset is whether a declaration type requires an asset reference.  Only top-level keys count: a required
// key inside an optional dictionary is only required once that dictionary is used.
func requiresAnAsset(schemas *appleSchemas, typeName string) bool {
	return slices.ContainsFunc(schemas.declarations, func(entry appleEntry) bool {
		return entry.Name == typeName && slices.ContainsFunc(entry.Keys, func(key appleKey) bool {
			return key.Required && assetReference.MatchString(key.Key)
		})
	})
}
