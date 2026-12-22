package profilegenerator

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jstext"
)

var (
	mentionsUserChannel = regexp.MustCompile(`(?i)user channel`)
	mentionsOneUser     = regexp.MustCompile(`(?i)one user`)
	mentionsALabel      = regexp.MustCompile(`(?i)\blabel`)
)

// notesSayWhoGetsItAndHowToScopeIt is whether delivery notes already say what the user channel note says.  The model is
// asked to write that note too, and can name the channel without saying who gets the profile or that it needs a label.
func notesSayWhoGetsItAndHowToScopeIt(deliveryNotes string) bool {
	return mentionsUserChannel.MatchString(deliveryNotes) && mentionsOneUser.MatchString(deliveryNotes) && mentionsALabel.MatchString(deliveryNotes)
}

func isForMacs(platformsNamed []string) bool {
	return len(platformsNamed) == 0 || slices.Contains(platformsNamed, "macOS")
}

// declarationWithUserScope is a declaration of a type that does nothing on a Mac unless Fleet delivers it to the user,
// scoped to the user, with a note saying what that means.  Anything else is returned as it is.
func declarationWithUserScope(schemas *appleSchemas, profile, deliveryNotes string, platformsNamed []string) (string, string) {
	declaration, err := jsjson.Parse([]byte(profile))
	if err != nil || declaration.Kind != jsjson.Object {
		return profile, deliveryNotes
	}
	declarationType := field(declaration, "Type")
	i := slices.IndexFunc(schemas.declarations, func(entry appleEntry) bool {
		return declarationType.Kind == jsjson.String && entry.Name == declarationType.String
	})
	if i == -1 || !slices.Contains(schemas.declarations[i].UserChannelOnly, "macOS") || !isForMacs(platformsNamed) {
		return profile, deliveryNotes
	}

	// Any other scope delivers it to the device channel, where it does nothing.
	if scope := field(declaration, "PayloadScope"); scope.Kind != jsjson.String || scope.String != "User" {
		// Placed after Type and Identifier, where Fleet's docs show it.
		scoped := jsjson.NewObject()
		scoped.Set("Type", declarationType)
		if identifier, ok := declaration.Get("Identifier"); ok {
			scoped.Set("Identifier", identifier)
		}
		scoped.Set("PayloadScope", jsjson.Value{Kind: jsjson.String, String: "User"})
		for _, key := range declaration.OrderedKeys() {
			if key != "Type" && key != "Identifier" && key != "PayloadScope" {
				scoped.Set(key, declaration.Fields[key])
			}
		}
		profile = jsjson.Stringify(scoped, "  ")
	}
	if !notesSayWhoGetsItAndHowToScopeIt(deliveryNotes) {
		deliveryNotes = joinNotes(deliveryNotes, "Fleet delivers this declaration through the Mac's user channel, so it reaches one user per Mac: the user created during setup on a Mac that enrolled automatically, or the user who turned on MDM from My device. It fails on iPhones and iPads, so scope it to Macs with a label.")
	}
	return profile, deliveryNotes
}

// mobileconfigUserScope is a .mobileconfig's root settings scoped to the user when one of its payloads does nothing on
// a Mac unless Fleet delivers the profile to the user, with a note saying what that means.  reason is why the profile
// can't be generated, when its payloads need both of a Mac's channels.
func mobileconfigUserScope(schemas *appleSchemas, payloads []jsjson.Value, profileSettings jsjson.Value, deliveryNotes string, platformsNamed []string) (settings jsjson.Value, notes, reason string) {
	payloads, profileSettings = jsonCompatibleItems(payloads), jsjson.JSONCompatible(profileSettings)
	// What holds each payload to one channel on macOS, by title where there is one.  Six payload types share
	// com.apple.MCX, each with its own keys, so a payload's settings say which of them it is, and one setting from an
	// entry that is only on the channel holds the whole payload to it.  With no setting recognized, every entry with
	// the name has to agree.
	titlesOnlyOnMacOSChannel := func(channelOnly func(appleEntry) []string) []string {
		isOnlyOnTheChannel := func(entry appleEntry) bool { return slices.Contains(channelOnly(entry), "macOS") }
		var titles []string
		for _, payload := range payloads {
			payloadType := field(payload, "payloadType")
			if payloadType.Kind != jsjson.String {
				continue
			}
			var entries []appleEntry
			for _, entry := range schemas.payloads {
				if entry.Name == payloadType.String {
					entries = append(entries, entry)
				}
			}
			var settingNames []string
			if settings := field(payload, "settings"); settings.Kind == jsjson.Object {
				settingNames = settings.OrderedKeys()
			}
			var withTheseSettings []appleEntry
			for _, entry := range entries {
				if slices.ContainsFunc(entry.Keys, func(key appleKey) bool { return slices.Contains(settingNames, key.Key) }) {
					withTheseSettings = append(withTheseSettings, entry)
				}
			}
			var holdingIt []appleEntry
			switch {
			case len(withTheseSettings) > 0:
				holdingIt = slices.DeleteFunc(withTheseSettings, func(entry appleEntry) bool { return !isOnlyOnTheChannel(entry) })
			case len(entries) > 0 && !slices.ContainsFunc(entries, func(entry appleEntry) bool { return !isOnlyOnTheChannel(entry) }):
				holdingIt = entries
			}
			if len(holdingIt) == 0 {
				continue
			}
			title := payloadType.String
			if len(holdingIt) == 1 && holdingIt[0].Title != "" {
				title = holdingIt[0].Title
			}
			if !slices.Contains(titles, title) {
				titles = append(titles, title)
			}
		}
		return titles
	}
	userChannelOnly := titlesOnlyOnMacOSChannel(func(entry appleEntry) []string { return entry.UserChannelOnly })
	if len(userChannelOnly) == 0 || !isForMacs(platformsNamed) {
		return profileSettings, deliveryNotes, ""
	}
	if deviceChannelOnly := titlesOnlyOnMacOSChannel(func(entry appleEntry) []string { return entry.DeviceChannelOnly }); len(deviceChannelOnly) > 0 {
		return profileSettings, deliveryNotes, fmt.Sprintf("On a Mac, Apple installs %s only for one user and %s only for the whole Mac, so they can't share a profile. Generate each one on its own.", listed(userChannelOnly), listed(deviceChannelOnly))
	}
	settings = profileSettings.Clone()
	settings.Set("PayloadScope", jsjson.Value{Kind: jsjson.String, String: "User"})
	if !notesSayWhoGetsItAndHowToScopeIt(deliveryNotes) {
		deliveryNotes = joinNotes(deliveryNotes, "Fleet delivers this profile through the Mac's user channel, so it reaches one user per Mac: the user created during setup on a Mac that enrolled automatically, or the user who turned on MDM from My device. It fails on iPhones and iPads, so scope it to Macs with a label.")
	}
	return settings, deliveryNotes, ""
}

var (
	appleTypePrefix         = regexp.MustCompile(`^com\.apple\.(configuration\.)?`)
	notIdentifierText       = regexp.MustCompile(`[^A-Za-z0-9.-]`)
	outerDots               = regexp.MustCompile(`^\.+|\.+$`)
	identifierWordCharacter = regexp.MustCompile(`[\w-]`)
)

// declarationWithUniqueIdentifier is a declaration whose Identifier ends in a random segment, token, unless the admin
// named the Identifier.
//
// The model writes the same Identifier whenever it is asked for the same declaration type, and an MDM that keys
// declarations on Identifier, as Fleet does, rejects the second.  The model can't count bytes either, so one that
// leaves no room for the segment within the 64 Apple allows is derived from the type instead: the longest declaration
// type is 59 bytes on its own.
func declarationWithUniqueIdentifier(declaration jsjson.Value, instructions, token string) (string, bool) {
	declarationType, identifier := field(declaration, "Type"), field(declaration, "Identifier")
	identifierFits := identifier.Kind == jsjson.String && identifier.String != "" && len(identifier.String) <= 64
	if identifierFits && identifier.String != declarationType.String && strings.Contains(identifier.String, ".") && namesIdentifier(instructions, identifier.String) {
		return "", false
	}
	stem := identifier.String
	if !identifierFits || len(identifier.String+"."+token) > 64 {
		const prefix = "com.example."
		segment := notIdentifierText.ReplaceAllString(appleTypePrefix.ReplaceAllString(declarationType.String, ""), "")
		segment = outerDots.ReplaceAllString(jstext.Slice(segment, 64-len(prefix)-len(".")-len(token)), "")
		stem = prefix + cmp.Or(segment, "declaration")
	}
	unique := jsjson.NewObject()
	unique.Set("Type", declarationType)
	unique.Set("Identifier", jsjson.Value{Kind: jsjson.String, String: stem + "." + token})
	for _, key := range declaration.OrderedKeys() {
		if key != "Type" && key != "Identifier" {
			unique.Set(key, declaration.Fields[key])
		}
	}
	return jsjson.Stringify(unique, "  "), true
}

// namesIdentifier is whether the instructions name an Identifier as a whole name.  A word such as "passcode", the type
// itself, or the start of a longer name such as the type can be in the instructions without the admin naming it as the
// Identifier.  A sentence's closing period still ends a name.
func namesIdentifier(instructions, identifier string) bool {
	isWordCharacter := func(s string) bool { return identifierWordCharacter.MatchString(s) }
	for from := 0; ; {
		at := strings.Index(instructions[from:], identifier)
		if at == -1 {
			return false
		}
		start, end := from+at, from+at+len(identifier)
		before := start == 0 || !isWordCharacter(instructions[start-1:start]) && instructions[start-1] != '.'
		after := end == len(instructions) || !isWordCharacter(instructions[end:end+1]) &&
			!(instructions[end] == '.' && end+1 < len(instructions) && isWordCharacter(instructions[end+1:end+2]))
		if before && after {
			return true
		}
		from = start + 1
	}
}

var maxFailedAttemptsKey = jstext.MustCompileRegexp(`<key>maxFailedAttempts</key>\s*<integer>\s*(\d+)\s*</integer>`)

// eraseWarning warns that a failed-attempt limit erases iPhones and iPads, or is empty.
//
// Apple's schema says only that the device "erases or locks", so the model describes the failed-attempt limit as a
// lock.  Said whatever platforms the instructions name, since a profile reaches every Apple host it is scoped to.
func eraseWarning(profileType ProfileType, profile string) string {
	var attempts string
	if profileType == ProfileTypeDDM {
		declaration, err := jsjson.Parse([]byte(profile))
		if err != nil {
			return ""
		}
		payload := field(declaration, "Payload")
		limit, ok := payload.Get("MaximumFailedAttempts")
		if declarationType := field(declaration, "Type"); !ok || declarationType.Kind != jsjson.String || declarationType.String != "com.apple.configuration.passcode.settings" || payload.Kind != jsjson.Object {
			return ""
		}
		attempts = jsjson.ToString(limit)
	} else {
		attempts = firstSubmatch(maxFailedAttemptsKey, profile)
		if attempts == "" {
			return ""
		}
	}
	return fmt.Sprintf("iPhones and iPads erase all of their data after %s failed passcode attempts. Macs lock instead.", attempts)
}
