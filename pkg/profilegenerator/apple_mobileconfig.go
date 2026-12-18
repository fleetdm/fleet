package profilegenerator

import (
	"cmp"
	"encoding/base64"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jstext"
)

// What a reason says each schema type takes.
var whatEachSchemaTypeTakes = map[string]string{
	"boolean":    "true or false",
	"integer":    "a whole number",
	"real":       "a number",
	"string":     "text",
	"data":       "base64 data",
	"date":       "a date",
	"array":      "a list",
	"dictionary": "a dictionary",
}

var (
	// Written for every payload dict, so a value the model gives for one of these is not kept.
	keysWrittenForEveryPayload = []string{"PayloadType", "PayloadUUID", "PayloadIdentifier", "PayloadVersion"}
	// Left out of the settings an admin is shown, since they describe the profile rather than enforce anything.
	keysThatEnforceNothing = []string{"PayloadType", "PayloadUUID", "PayloadIdentifier", "PayloadVersion", "PayloadDisplayName", "PayloadDescription"}

	uuidPattern   = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	trueOrOne     = regexp.MustCompile(`(?i)^(true|1)$`)
	booleanText   = regexp.MustCompile(`(?i)^(true|false|0|1)$`)
	pemArmor      = regexp.MustCompile(`-----(?:BEGIN|END)[^-]*-----`)
	base64Text    = regexp.MustCompile(`^[A-Za-z0-9+/]+={0,2}$`)
	fractionalUTC = regexp.MustCompile(`\.\d{3}Z$`)

	fleetVariable = regexp.MustCompile(`^\$(?:FLEET_(?:SECRET|HOST_SECRET|VAR)_\w+|\{FLEET_(?:SECRET|HOST_SECRET|VAR)_\w+\})$`)
	// dataVariable is a Fleet variable a data value can hold: a secret, expanded before Fleet reads the profile, or a
	// DigiCert or EJBCA certificate's data, which the read skips.  A host secret counts too, though Fleet rejects it in a
	// custom profile: kept out of base64, it stays where Fleet's upload check names it.
	dataVariable = regexp.MustCompile(`^\$\{?FLEET_(?:SECRET|HOST_SECRET|VAR_(?:DIGICERT|EJBCA)_DATA)_\w+\}?$`)
	secretInData = regexp.MustCompile(`<data>\s*\$\{?(FLEET_SECRET_\w+)\}?\s*</data>`)
)

// builtMobileconfig is a .mobileconfig written from the payloads and settings the model chose.
type builtMobileconfig struct {
	Profile          string
	SettingsEnforced []EnforcedSetting
	// UnusableValues says why each value that couldn't be written wasn't.  A profile with any is not the one that was
	// asked for.
	UnusableValues []string
}

// buildMobileconfig writes a .mobileconfig from payloads ({payloadType, payloadUUID?, settings}) and root-level
// settings, typing each value from Apple's schema.  newUUID makes each PayloadUUID the model didn't give.
//
// JSON can't tell a real from an integer that happens to be whole, or a date or base64 data from a string, so the
// schema's type decides wherever there is one, and a value that doesn't fit it is unusable rather than written as
// whatever JSON made it: a boolean key set to "disabled" deploys and does nothing.  A key the schema doesn't list, like
// any key of a third-party preference domain, is typed the way JSON typed it.
func buildMobileconfig(schemas *appleSchemas, payloads []jsjson.Value, profileSettings jsjson.Value, profileIdentifier, profileDisplayName, profileDescription string, newUUID func() string) builtMobileconfig {
	payloads = jsonCompatibleItems(payloads)
	profileSettings = jsjson.JSONCompatible(profileSettings)
	// Apple documents some payload types in several files, com.apple.MCX in six, so one name can have several entries.
	entriesNamed := func(name string) []appleEntry {
		var entries []appleEntry
		for _, entry := range schemas.payloads {
			if entry.Name == name {
				entries = append(entries, entry)
			}
		}
		return entries
	}
	var topLevelKeys []appleKey
	if entries := entriesNamed("TopLevel"); len(entries) > 0 {
		topLevelKeys = entries[0].Keys
	}
	var commonPayloadKeyNames []string
	if entries := entriesNamed("CommonPayloadKeys"); len(entries) > 0 {
		for _, key := range entries[0].Keys {
			commonPayloadKeyNames = append(commonPayloadKeyNames, key.Key)
		}
	}
	// A key that only means something on the root dict does nothing inside a payload, so one found there is moved up,
	// unless the payload's own type documents a key of that name.
	var rootOnlyKeyNames []string
	for _, key := range topLevelKeys {
		if !slices.Contains(commonPayloadKeyNames, key.Key) && key.Key != "PayloadContent" && !slices.Contains(rootOnlyKeyNames, key.Key) {
			rootOnlyKeyNames = append(rootOnlyKeyNames, key.Key)
		}
	}

	var unusableValues []string
	rootSettings := jsjson.NewObject()
	for _, key := range profileSettings.OrderedKeys() {
		if !slices.Contains(append(slices.Clone(keysWrittenForEveryPayload), "PayloadContent", "PayloadDisplayName", "PayloadDescription"), key) {
			rootSettings.Set(key, profileSettings.Fields[key])
		}
	}
	var usedIdentifierSuffixes, usedUUIDs []string
	type payloadDict struct {
		dict jsjson.Value
		keys []appleKey
	}
	payloadDicts := make([]payloadDict, 0, len(payloads))
	for _, payload := range payloads {
		payloadType := field(payload, "payloadType").String
		schemaEntries := entriesNamed(payloadType)
		var keySchemas []appleKey
		var ownKeyNames []string
		for _, entry := range schemaEntries {
			keySchemas = append(keySchemas, entry.Keys...)
		}
		for _, key := range keySchemas {
			ownKeyNames = append(ownKeyNames, key.Key)
		}
		payloadSettings := field(payload, "settings")
		settings := jsjson.NewObject()
		for _, key := range payloadSettings.OrderedKeys() {
			value := payloadSettings.Fields[key]
			if slices.Contains(rootOnlyKeyNames, key) && !slices.Contains(ownKeyNames, key) {
				if _, ok := rootSettings.Get(key); !ok {
					rootSettings.Set(key, value)
				}
				continue
			}
			settings.Set(key, value)
		}

		// Named for the entry that documents the most of what this payload sets.
		displayName := payloadType
		if len(schemaEntries) > 0 {
			best, bestCount := 0, -1
			for i, entry := range schemaEntries {
				var documented []string
				for _, key := range entry.Keys {
					if _, ok := settings.Get(key.Key); ok && !slices.Contains(documented, key.Key) {
						documented = append(documented, key.Key)
					}
				}
				if len(documented) > bestCount {
					best, bestCount = i, len(documented)
				}
			}
			displayName = schemaEntries[best].Title
		}
		segments := strings.Split(payloadType, ".")
		base := strings.ToLower(segments[len(segments)-1])
		suffix := base
		for count := 2; slices.Contains(usedIdentifierSuffixes, suffix); count++ {
			suffix = fmt.Sprintf("%s-%d", base, count)
		}
		usedIdentifierSuffixes = append(usedIdentifierSuffixes, suffix)

		// Either spelling names this payload's PayloadUUID, so another payload can reference it.  Its casing is kept,
		// since the reference repeats it as written.
		payloadUUID, ok := settings.Get("PayloadUUID")
		if !ok {
			payloadUUID, ok = payload.Get("payloadUUID")
		}
		switch {
		case !ok:
			payloadUUID = jsjson.Value{Kind: jsjson.String, String: strings.ToUpper(newUUID())}
		case payloadUUID.Kind != jsjson.String || !uuidPattern.MatchString(payloadUUID.String):
			unusableValues = append(unusableValues, fmt.Sprintf("The %s payload's PayloadUUID, %s, is not a UUID.", payloadType, jsjson.Stringify(payloadUUID, "")))
		case slices.Contains(usedUUIDs, strings.ToUpper(payloadUUID.String)):
			unusableValues = append(unusableValues, fmt.Sprintf("Two payloads share the PayloadUUID %s.", payloadUUID.String))
		}
		usedUUIDs = append(usedUUIDs, strings.ToUpper(jsjson.ToString(payloadUUID)))

		dict := jsjson.NewObject()
		dict.Set("PayloadDisplayName", jsjson.Value{Kind: jsjson.String, String: displayName})
		dict.Set("PayloadIdentifier", jsjson.Value{Kind: jsjson.String, String: profileIdentifier + "." + suffix})
		dict.Set("PayloadType", jsjson.Value{Kind: jsjson.String, String: payloadType})
		dict.Set("PayloadUUID", payloadUUID)
		dict.Set("PayloadVersion", jsjson.Value{Kind: jsjson.Number, Number: 1})
		for _, key := range settings.OrderedKeys() {
			if !slices.Contains(keysWrittenForEveryPayload, key) {
				dict.Set(key, settings.Fields[key])
			}
		}
		payloadDicts = append(payloadDicts, payloadDict{dict: dict, keys: keySchemas})
	}

	rootDict := jsjson.NewObject()
	content := jsjson.Value{Kind: jsjson.Array}
	for _, payload := range payloadDicts {
		content.Items = append(content.Items, payload.dict)
	}
	rootDict.Set("PayloadContent", content)
	for _, key := range rootSettings.OrderedKeys() {
		rootDict.Set(key, rootSettings.Fields[key])
	}
	if profileDescription != "" {
		rootDict.Set("PayloadDescription", jsjson.Value{Kind: jsjson.String, String: profileDescription})
	}
	rootDict.Set("PayloadDisplayName", jsjson.Value{Kind: jsjson.String, String: profileDisplayName})
	rootDict.Set("PayloadIdentifier", jsjson.Value{Kind: jsjson.String, String: profileIdentifier})
	rootDict.Set("PayloadType", jsjson.Value{Kind: jsjson.String, String: "Configuration"})
	rootDict.Set("PayloadUUID", jsjson.Value{Kind: jsjson.String, String: strings.ToUpper(newUUID())})
	rootDict.Set("PayloadVersion", jsjson.Value{Kind: jsjson.Number, Number: 1})

	rootKeys := slices.DeleteFunc(slices.Clone(topLevelKeys), func(key appleKey) bool { return key.Key == "PayloadContent" })
	rootKeys = append(rootKeys, appleKey{Key: "PayloadContent", Type: "array"})
	r := plistRenderer{
		unusableValues: &unusableValues,
		// Each payload dict is typed from its own payload type's keys, which the root's schema can't express.
		payloadKeysAt: func(i int) []appleKey { return payloadDicts[i].keys },
		payloadPathAt: func(i int) string { return field(payloads[i], "payloadType").String + "/" },
	}
	lines := r.render(rootDict, &appleKey{Type: "dictionary", Subkeys: rootKeys}, 0, "", true)

	// A null setting is left out of the profile, so it is left out of what the profile enforces too.
	settingsEnforced := []EnforcedSetting{}
	dicts := make([]jsjson.Value, 0, len(payloadDicts)+1)
	for _, payload := range payloadDicts {
		dicts = append(dicts, payload.dict)
	}
	root := rootDict.Clone()
	root.Delete("PayloadContent")
	for _, dict := range append(dicts, root) {
		for _, key := range dict.OrderedKeys() {
			value := dict.Fields[key]
			if slices.Contains(keysThatEnforceNothing, key) || value.Kind == jsjson.Null {
				continue
			}
			text := jsjson.ToString(value)
			if value.Kind == jsjson.Object || value.Kind == jsjson.Array {
				text = jsjson.Stringify(value, "")
			}
			settingsEnforced = append(settingsEnforced, EnforcedSetting{Name: key, Value: text})
		}
	}

	return builtMobileconfig{
		Profile: strings.Join(slices.Concat([]string{
			`<?xml version="1.0" encoding="UTF-8"?>`,
			`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">`,
			`<plist version="1.0">`,
		}, lines, []string{"</plist>", ""}), "\n"),
		SettingsEnforced: settingsEnforced,
		UnusableValues:   unusableValues,
	}
}

type plistRenderer struct {
	unusableValues *[]string
	payloadKeysAt  func(int) []appleKey
	payloadPathAt  func(int) string
}

// render is the property list lines for one value, typed by the schema key it was set on, if there is one.  isRoot is
// set while rendering the root dict's PayloadContent, whose items are each a payload typed from its own payload type.
func (r plistRenderer) render(value jsjson.Value, keySchema *appleKey, depth int, keyPath string, isRoot bool) []string {
	indent := strings.Repeat("\t", depth)
	var schemaType string
	var subkeys []appleKey
	if keySchema != nil {
		schemaType, subkeys = keySchema.Type, keySchema.Subkeys
	}
	_, isKnownType := whatEachSchemaTypeTakes[schemaType]

	switch value.Kind {
	case jsjson.Array:
		if isKnownType && schemaType != "array" {
			r.unusable(keyPath, schemaType, value)
		}
		lines := []string{indent + "<array>"}
		for i, item := range value.Items {
			var itemSchema *appleKey
			itemPath := fmt.Sprintf("%s[%d]", keyPath, i)
			switch {
			case isRoot:
				itemSchema = &appleKey{Type: "dictionary", Subkeys: r.payloadKeysAt(i)}
				itemPath = r.payloadPathAt(i)
			case len(subkeys) > 0:
				itemSchema = &subkeys[0]
			}
			lines = append(lines, r.render(item, itemSchema, depth+1, itemPath, false)...)
		}
		return append(lines, indent+"</array>")

	case jsjson.Object:
		if isKnownType && schemaType != "dictionary" {
			r.unusable(keyPath, schemaType, value)
		}
		lines := []string{indent + "<dict>"}
		for _, key := range value.OrderedKeys() {
			child := value.Fields[key]
			if child.Kind == jsjson.Null {
				continue
			}
			// Apple spells keys inconsistently, so the schema lookup tolerates a casing mismatch for typing's sake.  The
			// key itself is written exactly as given.
			var childSchema *appleKey
			for _, match := range []func(appleKey) bool{
				func(k appleKey) bool { return k.Key == key },
				func(k appleKey) bool { return strings.EqualFold(k.Key, key) },
				func(k appleKey) bool { return k.Key == "ANY" },
			} {
				if i := slices.IndexFunc(subkeys, match); i != -1 {
					childSchema = &subkeys[i] //nolint:nilaway // IndexFunc found it.
					break
				}
			}
			path := keyPath + "." + key
			if keyPath == "" || strings.HasSuffix(keyPath, "/") {
				path = keyPath + key
			}
			if !isXMLText(key) {
				r.unusableText(path)
			}
			lines = append(lines, indent+"\t<key>"+escapeXML(key)+"</key>")
			lines = append(lines, r.render(child, childSchema, depth+1, path, isRoot && depth == 0 && key == "PayloadContent")...)
		}
		return append(lines, indent+"</dict>")
	}

	plistType := plistTypeFor(value, schemaType)
	if plistType == "" {
		r.unusable(keyPath, schemaType, value)
		plistType = plistTypeFor(value, "")
	}
	switch plistType {
	case "boolean":
		if value.Kind == jsjson.Bool && value.Bool || value.Kind == jsjson.Number && value.Number == 1 || trueOrOne.MatchString(jsjson.ToString(value)) {
			return []string{indent + "<true/>"}
		}
		return []string{indent + "<false/>"}
	case "integer":
		// + 0 turns -0 into 0.
		number := math.Trunc(jsNumber(value)) + 0
		// The range Fleet's property list decoder reads.
		if number < math.MinInt64 || number >= 1<<64 {
			*r.unusableValues = append(*r.unusableValues, fmt.Sprintf("%s is outside the range of whole numbers a profile can hold.", keyPath))
		}
		// Every digit, where JavaScript rounds large numbers (-9223372036854775808 is -9223372036854776000, which the
		// decoder can't read) and writes exponents from 1e21.
		return []string{indent + "<integer>" + strconv.FormatFloat(number, 'f', 0, 64) + "</integer>"}
	case "real":
		return []string{indent + "<real>" + jsjson.ToString(jsjson.Value{Kind: jsjson.Number, Number: jsNumber(value)}) + "</real>"}
	case "data":
		text := jsjson.ToString(value)
		if variable := fleetVariableIn(text); variable != "" && !dataVariable.MatchString(variable) {
			*r.unusableValues = append(*r.unusableValues, fmt.Sprintf("%s takes base64 data, where Fleet can't put %s: use a secret variable ($FLEET_SECRET_<NAME>) that holds the base64.", keyPath, variable))
		}
		return []string{indent + "<data>" + base64DataFor(text) + "</data>"}
	case "date":
		date, ok := jstext.ParseDate(value.String)
		if !ok {
			r.unusable(keyPath, "date", value)
			return []string{indent + "<date></date>"}
		}
		// The only form a property list date takes: no fractional seconds, always UTC.
		return []string{indent + "<date>" + fractionalUTC.ReplaceAllString(jstext.ISOString(date), "Z") + "</date>"}
	}
	text := jsjson.ToString(value)
	if !isXMLText(text) {
		r.unusableText(keyPath)
	}
	return []string{indent + "<string>" + escapeXML(text) + "</string>"}
}

// unusableText records text a profile can't hold, which escaping can't fix.
func (r plistRenderer) unusableText(keyPath string) {
	*r.unusableValues = append(*r.unusableValues, fmt.Sprintf("%s has a character a profile can't contain.", keyPath))
}

// isXMLText is whether XML 1.0 allows every character of the text.
func isXMLText(text string) bool {
	if !utf8.ValidString(text) {
		return false
	}
	for _, r := range text {
		if r < 0x20 && r != '\t' && r != '\n' && r != '\r' || r == 0xFFFE || r == 0xFFFF {
			return false
		}
	}
	return true
}

func (r plistRenderer) unusable(keyPath, schemaType string, value jsjson.Value) {
	*r.unusableValues = append(*r.unusableValues, fmt.Sprintf("%s takes %s, not %s.", keyPath, whatEachSchemaTypeTakes[schemaType], jstext.Trunc(jsjson.Stringify(value, ""), 60, "...")))
}

// jsNumber is Number(value) in JavaScript for a number or a string.
func jsNumber(value jsjson.Value) float64 {
	if value.Kind == jsjson.Number {
		return value.Number
	}
	return jstext.Number(jsjson.ToString(value))
}

// plistTypeFor is the property list type for a scalar value: boolean, integer, real, data, date, or string, or empty
// when the schema gives a type the value doesn't fit.
func plistTypeFor(value jsjson.Value, schemaType string) string {
	isNumeric := (value.Kind == jsjson.Number || value.Kind == jsjson.String && jstext.Trim(value.String) != "") && isFinite(jsNumber(value))
	switch schemaType {
	case "boolean":
		if value.Kind == jsjson.Bool || value.Kind == jsjson.Number && (value.Number == 0 || value.Number == 1) || booleanText.MatchString(jsjson.ToString(value)) {
			return "boolean"
		}
	case "integer":
		if isNumeric && jsNumber(value) == math.Trunc(jsNumber(value)) {
			return "integer"
		}
	case "real":
		if isNumeric {
			return "real"
		}
	case "string":
		return "string"
	case "data", "date":
		if value.Kind == jsjson.String {
			return schemaType
		}
	}
	if _, ok := whatEachSchemaTypeTakes[schemaType]; ok {
		return ""
	}
	// No schema type, or one like "any" that accepts whatever JSON gave.
	switch value.Kind {
	case jsjson.Bool:
		return "boolean"
	case jsjson.Number:
		if value.Number == math.Trunc(value.Number) && isFinite(value.Number) {
			return "integer"
		}
		return "real"
	}
	return "string"
}

func isFinite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

// base64DataFor is the base64 text a <data> element holds.
//
// Apple types shared secrets and certificates as data, which the model is asked to give as base64.  A PEM
// certificate's armor isn't part of that base64, and a value that isn't base64 at all is the plain text the model
// forgot to encode, so it is encoded here.  A Fleet variable a data value can hold is kept as it is: Fleet puts the
// value in its place as it is, and once encoded it is no longer a variable Fleet can find.
func base64DataFor(value string) string {
	if variable := fleetVariableIn(value); dataVariable.MatchString(variable) {
		return variable
	}
	withoutArmor := jstext.WithoutSpaces(pemArmor.ReplaceAllString(value, ""))
	if withoutArmor != "" && len(withoutArmor)%4 == 0 && base64Text.MatchString(withoutArmor) {
		return withoutArmor
	}
	return base64.StdEncoding.EncodeToString([]byte(value))
}

// fleetVariableIn is value's Fleet variable when the value is one alone, PEM armor or not, or empty.
func fleetVariableIn(value string) string {
	if variable := jstext.Trim(pemArmor.ReplaceAllString(value, "")); fleetVariable.MatchString(variable) {
		return variable
	}
	return ""
}

// secretDataNote tells the admin to store each secret a data value holds as base64, since Fleet puts the secret's
// value in as it is, and a profile whose data isn't base64 doesn't upload.
func secretDataNote(profileType ProfileType, profile string) string {
	if profileType != ProfileTypeMobileconfig {
		return ""
	}
	var secrets []string
	for _, match := range secretInData.FindAllStringSubmatch(profile, -1) {
		secrets = append(secrets, "$"+match[1])
	}
	if len(secrets) == 0 {
		return ""
	}
	return "Store " + listed(uniqueStrings(secrets)) + " as base64 -- for a certificate, its PEM text without the BEGIN and END lines -- since Fleet puts the value into the profile's data as it is."
}

// mobileconfigWrittenFromPayloadSettings is a .mobileconfig response with its configurationProfile and
// settingsEnforced written from the payloads and settings it holds, when it holds usable ones.  token is the random
// last segment of the profile's PayloadIdentifier.
//
// A response with an unusable payload or value is a failed generation, with the reason when there is one, even when
// the model also wrote a document of its own: a profile missing part of what the model chose is not the profile that
// was asked for.
func mobileconfigWrittenFromPayloadSettings(schemas *appleSchemas, rawResult jsjson.Value, token string, newUUID func() string) jsjson.Value {
	payloads := field(rawResult, "payloads")
	if payloads.Kind != jsjson.Array || len(payloads.Items) == 0 {
		return rawResult
	}
	for _, payload := range payloads.Items {
		if payload.Kind != jsjson.Object || field(payload, "payloadType").Kind != jsjson.String || field(payload, "settings").Kind != jsjson.Object {
			return rawResult
		}
	}
	var filename string
	if name := field(rawResult, "profileFilename"); isTruthy(name) {
		filename = jsjson.ToString(name)
	}
	stem := cmp.Or(jstext.KebabCase(mobileconfigExtension.ReplaceAllString(filename, "")), "profile")
	profileSettings := field(rawResult, "profileSettings")
	if profileSettings.Kind != jsjson.Object {
		profileSettings = jsjson.NewObject()
	}
	displayName := stem
	if name := field(rawResult, "profileDisplayName"); name.Kind == jsjson.String && jstext.Trim(name.String) != "" {
		displayName = name.String
	}
	var description string
	if text := field(rawResult, "profileDescription"); text.Kind == jsjson.String {
		description = text.String
	}
	// A random last segment, so two profiles generated for the same request never share a PayloadIdentifier: an MDM
	// that keys profiles on it, as Fleet does, rejects the second.
	built := buildMobileconfig(schemas, payloads.Items, profileSettings, "com.example."+stem+"."+token, displayName, description, newUUID)

	response := rawResult.Clone()
	if len(built.UnusableValues) > 0 {
		response.Set("couldNotGenerateProfile", jsjson.Value{Kind: jsjson.Bool, Bool: true})
		response.Set("reasonWhyAProfileCouldNotBeGenerated", jsjson.Value{Kind: jsjson.String, String: strings.Join(built.UnusableValues, " ")})
		return response
	}
	settings := jsjson.Value{Kind: jsjson.Array}
	for _, setting := range built.SettingsEnforced {
		item := jsjson.NewObject()
		item.Set("name", jsjson.Value{Kind: jsjson.String, String: setting.Name})
		item.Set("value", jsjson.Value{Kind: jsjson.String, String: setting.Value})
		settings.Items = append(settings.Items, item)
	}
	response.Set("configurationProfile", jsjson.Value{Kind: jsjson.String, String: built.Profile})
	response.Set("settingsEnforced", settings)
	return response
}

var mobileconfigExtension = regexp.MustCompile(`(?i)\.mobileconfig$`)

// jsonCompatibleItems is jsjson.JSONCompatible for each of values.
func jsonCompatibleItems(values []jsjson.Value) []jsjson.Value {
	compatible := make([]jsjson.Value, len(values))
	for i, v := range values {
		compatible[i] = jsjson.JSONCompatible(v)
	}
	return compatible
}
