package profilegenerator

import (
	"encoding/base64"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
	"github.com/micromdm/plist"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testAppleSchemas(t *testing.T) *appleSchemas {
	t.Helper()
	schemas, err := loadAppleSchemas()
	require.NoError(t, err)
	return schemas
}

func sequentialUUIDs() func() string {
	n := 0
	return func() string {
		n++
		return fmt.Sprintf("00000000-0000-4000-8000-%012d", n)
	}
}

func buildTestMobileconfig(t *testing.T, payloads, profileSettings string) builtMobileconfig {
	t.Helper()
	settings := jsjson.NewObject()
	if profileSettings != "" {
		settings = mustParseJSON(profileSettings)
	}
	return buildMobileconfig(testAppleSchemas(t), mustParseJSON(payloads).Items, settings, "com.example.test", "Test", "", sequentialUUIDs())
}

func TestMobileconfigTypesValuesFromAppleSchema(t *testing.T) {
	built := buildTestMobileconfig(t, `[
		{"payloadType": "com.apple.mobiledevice.passwordpolicy", "settings": {"forcePIN": 1, "minLength": "8", "allowSimple": "FALSE"}},
		{"payloadType": ".GlobalPreferences", "settings": {"com.apple.autologout.AutoLogOutDelay": 600}},
		{"payloadType": "com.apple.system-extension-policy", "settings": {"AllowedSystemExtensions": {"ABCDE12345": ["com.acme.agent.extension"]}}}
	]`, `{"RemovalDate": "2027-01-01T08:30:00.000Z"}`)
	assert.Empty(t, built.UnusableValues)
	assert.Empty(t, whyNotWellFormed(built.Profile))
	profile := withoutWhitespace(built.Profile)
	assert.Contains(t, profile, "<key>forcePIN</key><true/>")
	assert.Contains(t, profile, "<key>minLength</key><integer>8</integer>")
	assert.Contains(t, profile, "<key>allowSimple</key><false/>")
	assert.Contains(t, profile, "<key>com.apple.autologout.AutoLogOutDelay</key><real>600</real>")
	assert.Contains(t, profile, "<key>ABCDE12345</key><array><string>com.acme.agent.extension</string></array>")
	assert.Contains(t, profile, "<key>RemovalDate</key><date>2027-01-01T08:30:00Z</date>")
}

func TestMobileconfigWritesDataAsBase64(t *testing.T) {
	built := buildTestMobileconfig(t, `[
		{"payloadType": "com.apple.security.root", "settings": {"PayloadCertificateFileName": "root.cer", "PayloadContent": "-----BEGIN CERTIFICATE-----\nTUlJQmlqQ0NB\n-----END CERTIFICATE-----"}},
		{"payloadType": "com.apple.vpn.managed", "settings": {"VPNType": "IPSec", "IPSec": {"SharedSecret": "S3cret&<x>"}}}
	]`, "")
	assert.Empty(t, built.UnusableValues)
	assert.Empty(t, whyNotWellFormed(built.Profile))
	assert.Contains(t, built.Profile, "<data>TUlJQmlqQ0NB</data>")
	assert.Contains(t, built.Profile, "<data>"+base64.StdEncoding.EncodeToString([]byte("S3cret&<x>"))+"</data>")
}

func TestAppleSchemaDropsRequiredFlagsAPayloadWorksWithout(t *testing.T) {
	schemas := testAppleSchemas(t)
	i := slices.IndexFunc(schemas.payloads, func(entry appleEntry) bool { return entry.Name == "com.apple.screensaver" })
	require.NotEqual(t, -1, i)
	j := slices.IndexFunc(schemas.payloads[i].Keys, func(key appleKey) bool { return key.Key == "moduleName" })
	require.NotEqual(t, -1, j, "Apple dropped moduleName, so requiredOnlyInAppleManifest can drop it too")
	assert.False(t, schemas.payloads[i].Keys[j].Required)
}

func TestMobileconfigKeepsAFleetVariableForData(t *testing.T) {
	encoded := func(value string) string { return base64.StdEncoding.EncodeToString([]byte(value)) }
	for _, tc := range []struct{ value, want string }{
		{"$FLEET_SECRET_ESCROW_CERT", "$FLEET_SECRET_ESCROW_CERT"},
		{" ${FLEET_SECRET_ESCROW_CERT}\n", "${FLEET_SECRET_ESCROW_CERT}"},
		{"-----BEGIN CERTIFICATE-----\n$FLEET_SECRET_ESCROW_CERT\n-----END CERTIFICATE-----", "$FLEET_SECRET_ESCROW_CERT"},
		{"$FLEET_HOST_SECRET_ESCROW_CERT", "$FLEET_HOST_SECRET_ESCROW_CERT"},
		{"$FLEET_VAR_DIGICERT_DATA_ESCROW", "$FLEET_VAR_DIGICERT_DATA_ESCROW"},
		{"$FLEET_SECRET_ESCROW_CERT, again", encoded("$FLEET_SECRET_ESCROW_CERT, again")},
		{"${FLEET_SECRET_ESCROW_CERT", encoded("${FLEET_SECRET_ESCROW_CERT")},
		{"$OTHER_SECRET_ESCROW_CERT", encoded("$OTHER_SECRET_ESCROW_CERT")},
	} {
		settings := `{"PayloadCertificateFileName": "escrow.cer", "PayloadContent": ` + jsjson.Quote(tc.value) + `}`
		built := buildTestMobileconfig(t, `[{"payloadType": "com.apple.security.pkcs1", "settings": `+settings+`}]`, "")
		assert.Empty(t, built.UnusableValues, tc.value)
		assert.Contains(t, built.Profile, "<data>"+tc.want+"</data>", tc.value)
	}

	// Fleet reads the profile with any other variable still in it, and that isn't base64.
	built := buildTestMobileconfig(t, `[{"payloadType": "com.apple.security.pkcs1", "settings": {"PayloadContent": "$FLEET_VAR_HOST_UUID"}}]`, "")
	assert.Equal(t, []string{"com.apple.security.pkcs1/PayloadContent takes base64 data, where Fleet can't put $FLEET_VAR_HOST_UUID: use a secret variable ($FLEET_SECRET_<NAME>) that holds the base64."}, built.UnusableValues)
}

func TestSecretDataNote(t *testing.T) {
	profile := "<data>$FLEET_SECRET_A</data><data>\n\t${FLEET_SECRET_B}\n</data><data>$FLEET_SECRET_A</data><string>$FLEET_SECRET_C</string>"
	assert.Equal(t, "Store $FLEET_SECRET_A and $FLEET_SECRET_B as base64 -- for a certificate, its PEM text without the BEGIN and END lines -- since Fleet puts the value into the profile's data as it is.", secretDataNote(ProfileTypeMobileconfig, profile))
	assert.Empty(t, secretDataNote(ProfileTypeMobileconfig, "<string>$FLEET_SECRET_C</string><data>$FLEET_VAR_DIGICERT_DATA_X</data>"))
	assert.Empty(t, secretDataNote(ProfileTypeDDM, profile))
}

func TestMobileconfigWritesRootLevelKeysOnTheRootDict(t *testing.T) {
	built := buildTestMobileconfig(t, `[{"payloadType": "com.apple.applicationaccess", "settings": {"allowCamera": false, "PayloadScope": "System"}}]`,
		`{"PayloadRemovalDisallowed": true, "PayloadUUID": "NOT-SETTABLE"}`)
	assert.Empty(t, built.UnusableValues)
	rootPart := built.Profile[strings.LastIndex(built.Profile, "</array>"):]
	assert.Contains(t, withoutWhitespace(rootPart), "<key>PayloadRemovalDisallowed</key><true/>")
	assert.Contains(t, withoutWhitespace(rootPart), "<key>PayloadScope</key><string>System</string>")
	assert.NotContains(t, rootPart, "NOT-SETTABLE")
	var names []string
	for _, setting := range built.SettingsEnforced {
		names = append(names, setting.Name)
	}
	assert.Equal(t, []string{"PayloadRemovalDisallowed", "PayloadScope", "allowCamera"}, slices.Sorted(slices.Values(names)))
}

func TestMobileconfigReportsValuesThatDoNotFit(t *testing.T) {
	built := buildTestMobileconfig(t, `[
		{"payloadType": "com.apple.applicationaccess", "settings": {"allowCamera": "disabled", "allowAirDrop": [false]}},
		{"payloadType": "com.apple.mobiledevice.passwordpolicy", "settings": {"minLength": 8.5}}
	]`, `{"RemovalDate": "next tuesday", "PayloadScope": {"level": "System"}}`)
	assert.Equal(t, []string{
		`PayloadScope takes text, not {"level":"System"}.`,
		`RemovalDate takes a date, not "next tuesday".`,
		`com.apple.applicationaccess/allowAirDrop takes true or false, not [false].`,
		`com.apple.applicationaccess/allowCamera takes true or false, not "disabled".`,
		`com.apple.mobiledevice.passwordpolicy/minLength takes a whole number, not 8.5.`,
	}, slices.Sorted(slices.Values(built.UnusableValues)))
}

func TestMobileconfigTypesUnlistedKeysTheWayJSONTypedThem(t *testing.T) {
	built := buildTestMobileconfig(t, `[{"payloadType": "com.google.Chrome", "settings": {"RestoreOnStartup": 4, "SomeRatio": 1.5, "BrowserSignin": true, "HomepageLocation": "https://example.com"}}]`, "")
	assert.Empty(t, built.UnusableValues)
	profile := withoutWhitespace(built.Profile)
	assert.Contains(t, profile, "<key>RestoreOnStartup</key><integer>4</integer>")
	assert.Contains(t, profile, "<key>SomeRatio</key><real>1.5</real>")
	assert.Contains(t, profile, "<key>BrowserSignin</key><true/>")
}

func TestMobileconfigLeavesOutNullSettings(t *testing.T) {
	built := buildTestMobileconfig(t, `[{"payloadType": "com.apple.applicationaccess", "settings": {"allowCamera": false, "allowAirDrop": null}}]`, "")
	assert.Empty(t, built.UnusableValues)
	assert.NotContains(t, built.Profile, "allowAirDrop")
	assert.Equal(t, []EnforcedSetting{{Name: "allowCamera", Value: "false"}}, built.SettingsEnforced)
}

func TestMobileconfigRequiresUniquePayloadUUIDs(t *testing.T) {
	const uuid = "AAAAAAAA-1111-2222-3333-444444444444"
	built := buildTestMobileconfig(t, `[
		{"payloadType": "com.apple.security.root", "payloadUUID": "`+uuid+`", "settings": {}},
		{"payloadType": "com.apple.security.pkcs1", "settings": {"PayloadUUID": "`+strings.ToLower(uuid)+`"}}
	]`, "")
	assert.Equal(t, []string{"Two payloads share the PayloadUUID " + strings.ToLower(uuid) + "."}, built.UnusableValues)
	built = buildTestMobileconfig(t, `[{"payloadType": "com.apple.applicationaccess", "payloadUUID": 12345, "settings": {"allowCamera": false}}]`, "")
	assert.Equal(t, []string{"The com.apple.applicationaccess payload's PayloadUUID, 12345, is not a UUID."}, built.UnusableValues)
}

func TestMobileconfigJavaScriptDetails(t *testing.T) {
	// Number-like keys come first, as Object.keys orders them, a number JSON can't hold is 0, as the JavaScript
	// generator's framework passes it, and a second payload of a type gets its own identifier suffix.
	built := buildTestMobileconfig(t, `[
		{"payloadType": "com.google.Chrome", "settings": {"b": 1e400, "2": "x", "a": 4}},
		{"payloadType": "com.google.Chrome", "settings": {}}
	]`, "")
	assert.Empty(t, built.UnusableValues)
	assert.True(t, appearsInOrder(withoutWhitespace(built.Profile), "<key>2</key><string>x</string>", "<key>b</key><integer>0</integer>", "<key>a</key><integer>4</integer>"))
	assert.Contains(t, built.Profile, "<string>com.example.test.chrome</string>")
	assert.Contains(t, built.Profile, "<string>com.example.test.chrome-2</string>")
	assert.Contains(t, built.Profile, "<string>00000000-0000-4000-8000-000000000003</string>", "the root's UUID comes after the payloads'")
}

// Values a profile can't hold fail the profile rather than writing one Fleet can't read.
func TestMobileconfigValuesAProfileCantHold(t *testing.T) {
	built := buildTestMobileconfig(t, `[{"payloadType": "com.google.Chrome", "settings": {
		"tooLarge": 1e21, "tooSmall": -1e19, "null\u0000": true, "verticalTab": "line1\u000bline2"
	}}]`, `{"profileDisplayName": "IT\u0000Profile"}`)
	assert.ElementsMatch(t, []string{
		"com.google.Chrome/tooLarge is outside the range of whole numbers a profile can hold.",
		"com.google.Chrome/tooSmall is outside the range of whole numbers a profile can hold.",
		"com.google.Chrome/null\u0000 has a character a profile can't contain.",
		"com.google.Chrome/verticalTab has a character a profile can't contain.",
		"profileDisplayName has a character a profile can't contain.",
	}, built.UnusableValues)

	// The edges of the range Fleet reads, and text that only needs escaping, make a profile Fleet can read.
	built = buildTestMobileconfig(t, `[{"payloadType": "com.google.Chrome", "settings": {
		"largest": 1e19, "smallest": -9223372036854775808, "escaped": "IT & Support <team>", "whitespace": "line1\nline2\ttab", "negativeZero": -0
	}}]`, `{"profileDisplayName": "IT & Support"}`)
	require.Empty(t, built.UnusableValues)
	var decoded map[string]any
	// Fleet reads profiles with this decoder.
	require.NoError(t, plist.Unmarshal([]byte(built.Profile), &decoded))
	chrome := decoded["PayloadContent"].([]any)[0].(map[string]any)
	assert.EqualValues(t, uint64(1e19), chrome["largest"])
	assert.EqualValues(t, int64(math.MinInt64), chrome["smallest"])
	assert.Equal(t, "IT & Support <team>", chrome["escaped"])
	assert.Equal(t, "line1\nline2\ttab", chrome["whitespace"])
	assert.Contains(t, built.Profile, "<key>negativeZero</key>\n\t\t\t<integer>0</integer>")
}

func TestMobileconfigWrittenFromPayloadSettings(t *testing.T) {
	schemas := testAppleSchemas(t)
	response := mobileconfigWrittenFromPayloadSettings(schemas, mustParseJSON(`{"profileFilename": "Camera Restrictions.mobileconfig", "profileDisplayName": "Camera", "payloads": [{"payloadType": "com.apple.applicationaccess", "settings": {"allowCamera": false}}]}`), "a1b2c3d4", sequentialUUIDs())
	profile := field(response, "configurationProfile").String
	assert.Contains(t, withoutWhitespace(profile), "<key>PayloadIdentifier</key><string>com.example.camera-restrictions.a1b2c3d4</string>")
	assert.Contains(t, withoutWhitespace(profile), "<key>PayloadDisplayName</key><string>Camera</string>")

	// A response with an unusable value fails, even when the model also wrote a document of its own.
	response = mobileconfigWrittenFromPayloadSettings(schemas, mustParseJSON(`{"profileFilename": "camera.mobileconfig", "configurationProfile": "<?xml version=\"1.0\"?><plist version=\"1.0\"><dict/></plist>", "payloads": [{"payloadType": "com.apple.applicationaccess", "settings": {"allowCamera": "disabled"}}]}`), "a1b2c3d4", sequentialUUIDs())
	assert.True(t, isTruthy(field(response, "couldNotGenerateProfile")))
	assert.Regexp(t, `allowCamera takes true or false`, field(response, "reasonWhyAProfileCouldNotBeGenerated").String)

	// A response without usable payloads is left as it is.
	raw := mustParseJSON(`{"payloads": [{"payloadType": "x", "settings": "not a dict"}]}`)
	assert.Equal(t, jsjson.Stringify(raw, ""), jsjson.Stringify(mobileconfigWrittenFromPayloadSettings(schemas, raw, "a1b2c3d4", sequentialUUIDs()), ""))
}

func mobileconfigWith(payloadType string, keyNames ...string) string {
	var keys strings.Builder
	for _, keyName := range keyNames {
		keys.WriteString("<key>" + keyName + "</key><true/>")
	}
	return `<plist version="1.0"><dict><key>PayloadContent</key><array><dict><key>PayloadType</key><string>` + payloadType + `</string>` + keys.String() + `</dict></array><key>PayloadType</key><string>Configuration</string></dict></plist>`
}

func TestLifecycleNotes(t *testing.T) {
	schemas := testAppleSchemas(t)
	notes := func(p appleProfileForNotes) []string { return lifecycleNotes(schemas, p) }
	payloads := func(json string) []jsjson.Value { return mustParseJSON(json).Items }

	// Every platform that deprecates a key in the same version, in one sentence.
	assert.Equal(t, []string{
		"Apple deprecated allowWritingTools in iOS, macOS, and visionOS 26.4; it still works for now.",
		"allowWritingTools only works on supervised iOS and visionOS devices.",
	}, notes(appleProfileForNotes{profileType: ProfileTypeMobileconfig, profile: mobileconfigWith("com.apple.applicationaccess", "allowWritingTools")}))

	// What only works on supervised devices, on the platforms the instructions name.
	airDropAndCamera := payloads(`[{"payloadType": "com.apple.applicationaccess", "settings": {"allowAirDrop": false, "allowCamera": false}}]`)
	profile := mobileconfigWith("com.apple.applicationaccess", "allowAirDrop", "allowCamera")
	assert.Equal(t, []string{"allowAirDrop only works on supervised iOS devices."}, notes(appleProfileForNotes{profileType: ProfileTypeMobileconfig, profile: profile, payloads: airDropAndCamera, platformsNamed: []string{"iOS"}}))
	assert.Empty(t, notes(appleProfileForNotes{profileType: ProfileTypeMobileconfig, profile: profile, payloads: airDropAndCamera, platformsNamed: []string{"macOS"}}))

	// Not again what the notes already say about supervision.
	assert.Equal(t, []string{"Apple deprecated allowWritingTools in iOS, macOS, and visionOS 26.4; it still works for now."},
		notes(appleProfileForNotes{profileType: ProfileTypeMobileconfig, profile: mobileconfigWith("com.apple.applicationaccess", "allowWritingTools"), deliveryNotes: "Writing Tools can only be turned off on supervised iPhones."}))

	// Still what needs supervision when the notes only say it of something else.
	airDropAndAccounts := payloads(`[{"payloadType": "com.apple.applicationaccess", "settings": {"allowAirDrop": false, "allowAccountModification": false}}]`)
	profile = mobileconfigWith("com.apple.applicationaccess", "allowAirDrop", "allowAccountModification")
	assert.Equal(t, []string{"allowAccountModification only works on supervised iOS devices."},
		notes(appleProfileForNotes{profileType: ProfileTypeMobileconfig, profile: profile, payloads: airDropAndAccounts, platformsNamed: []string{"iOS"}, deliveryNotes: "AirDrop can only be turned off on supervised iPhones."}))
	assert.Empty(t, notes(appleProfileForNotes{profileType: ProfileTypeMobileconfig, profile: profile, payloads: airDropAndAccounts, platformsNamed: []string{"iOS"}, deliveryNotes: "Both restrictions require supervised iPhones."}))

	// A note about unsupervised devices isn't one about supervision.
	assert.Equal(t, []string{"allowAirDrop only works on supervised iOS devices."},
		notes(appleProfileForNotes{profileType: ProfileTypeMobileconfig, profile: mobileconfigWith("com.apple.applicationaccess", "allowAirDrop"), payloads: payloads(`[{"payloadType": "com.apple.applicationaccess", "settings": {"allowAirDrop": false}}]`), platformsNamed: []string{"iOS"}, deliveryNotes: "Unsupervised iPhones keep AirDrop."}))

	// A payload type or declaration that needs supervision, without repeating it for each of its keys.
	assert.Equal(t, []string{"com.apple.homescreenlayout only works on supervised iOS devices."},
		notes(appleProfileForNotes{profileType: ProfileTypeMobileconfig, profile: mobileconfigWith("com.apple.homescreenlayout", "Dock"), payloads: payloads(`[{"payloadType": "com.apple.homescreenlayout", "settings": {"Dock": []}}]`), platformsNamed: []string{"iOS"}}))
	declaration := `{"Type": "com.apple.configuration.intelligence.settings", "Identifier": "com.example.intelligence", "Payload": {"AllowGenmoji": false}}`
	assert.Equal(t, []string{"com.apple.configuration.intelligence.settings only works on supervised iOS devices."}, notes(appleProfileForNotes{profileType: ProfileTypeDDM, profile: declaration, platformsNamed: []string{"iOS"}}))
	assert.Empty(t, notes(appleProfileForNotes{profileType: ProfileTypeDDM, profile: declaration, platformsNamed: []string{"macOS"}}))

	// Only the platforms the instructions name.
	assert.Equal(t, []string{"Apple deprecated allowWritingTools in macOS 26.4; it still works for now."},
		notes(appleProfileForNotes{profileType: ProfileTypeMobileconfig, profile: mobileconfigWith("com.apple.applicationaccess", "allowWritingTools"), platformsNamed: []string{"macOS"}}))

	// A payload type that stops working, without repeating it for each of its keys.
	assert.Equal(t, []string{"com.apple.SoftwareUpdate stops working in macOS 27.0."},
		notes(appleProfileForNotes{profileType: ProfileTypeMobileconfig, profile: mobileconfigWith("com.apple.SoftwareUpdate", "AutomaticallyInstallMacOSUpdates")}))

	// A key is looked up under its own payload type by its full path when the profile was written from settings.
	profile = mobileconfigWith("com.apple.extensiblesso", "PlatformSSO", "AuthenticationMethod")
	assert.Empty(t, notes(appleProfileForNotes{profileType: ProfileTypeMobileconfig, profile: profile, payloads: payloads(`[{"payloadType": "com.apple.extensiblesso", "settings": {"PlatformSSO": {"AuthenticationMethod": "Password"}}}]`)}))
	assert.Equal(t, []string{"Apple deprecated AuthenticationMethod in macOS 14.0; it still works for now."},
		notes(appleProfileForNotes{profileType: ProfileTypeMobileconfig, profile: profile, payloads: payloads(`[{"payloadType": "com.apple.extensiblesso", "settings": {"AuthenticationMethod": "Password"}}]`)}))
	assert.Empty(t, notes(appleProfileForNotes{profileType: ProfileTypeMobileconfig, profile: profile, payloads: payloads(`[
		{"payloadType": "com.apple.extensiblesso", "settings": {"PlatformSSO": {"AuthenticationMethod": "Password"}}},
		{"payloadType": "com.apple.applicationaccess", "settings": {"allowCamera": false}}
	]`)}))

	// A declaration's minimum OS only where the .mobileconfig it was chosen over worked on an older one.
	assert.Equal(t, []string{"This declaration needs iOS 15.0 and macOS 13.0 or later."}, notes(appleProfileForNotes{
		profileType:             ProfileTypeDDM,
		profile:                 `{"Type": "com.apple.configuration.passcode.settings", "Identifier": "com.example.passcode", "Payload": {"MinimumLength": 8}}`,
		mobileconfigAlternative: []string{"com.apple.mobiledevice.passwordpolicy/minLength"},
	}))
}

func TestApplePlatformsNamed(t *testing.T) {
	for instructions, want := range map[string][]string{
		"Turn off AirDrop on Macs and iPhones":  {"macOS", "iOS"},
		"Require a passcode on iPadOS":          {"iOS"},
		"Turn off the screen saver on Apple TV": {"tvOS"},
		"Block MAC address randomization":       nil,
		"Turn off AirDrop":                      nil,
	} {
		assert.Equal(t, want, applePlatformsNamed(instructions), instructions)
	}
}

func TestDeclarationIdentifiers(t *testing.T) {
	unique := func(declaration, instructions string) jsjson.Value {
		t.Helper()
		profile, replaced := declarationWithUniqueIdentifier(mustParseJSON(declaration), instructions, "a1b2c3d4")
		require.True(t, replaced)
		return mustParseJSON(profile)
	}
	osUpdate := `{"Type": "com.apple.configuration.softwareupdate.enforcement.specific", "Identifier": "%s", "Payload": {"TargetOSVersion": "18.4", "TargetLocalDateTime": "2026-12-26T00:00:00"}}`

	// A longer one is replaced with one derived from the declaration type.
	declaration := unique(fmt.Sprintf(osUpdate, "com.example.configuration.softwareupdate.enforcement.specific.ios-18-4-0"), "")
	assert.Equal(t, "com.example.softwareupdate.enforcement.specific.a1b2c3d4", field(declaration, "Identifier").String)
	assert.JSONEq(t, `{"TargetOSVersion": "18.4", "TargetLocalDateTime": "2026-12-26T00:00:00"}`, jsjson.Stringify(field(declaration, "Payload"), ""))

	// So is one that fits but leaves no room for the random segment.
	declaration = unique(fmt.Sprintf(osUpdate, "com.acme."+strings.Repeat("a", 50)), "")
	assert.Equal(t, "com.example.softwareupdate.enforcement.specific.a1b2c3d4", field(declaration, "Identifier").String)

	// One is added when there is none, cut without an empty segment for a Type longer than any Apple publishes.
	declaration = unique(`{"Type": "com.apple.configuration.`+strings.Repeat("a", 42)+"."+strings.Repeat("b", 30)+`", "Payload": {}}`, "")
	assert.Regexp(t, `^com\.example\.a{42}\.a1b2c3d4$`, field(declaration, "Identifier").String)

	// The random segment is appended to the one the model wrote, after Type and Identifier.
	passcode := `{"Type": "com.apple.configuration.passcode.settings", "Identifier": "%s", "Payload": {"MinimumLength": 8}}` //nolint:gosec // A passcode policy, not a credential.
	profile, replaced := declarationWithUniqueIdentifier(mustParseJSON(fmt.Sprintf(passcode, "com.acme.passcode")), "", "a1b2c3d4")
	require.True(t, replaced)
	// Compared as text, since the order of the keys is the point.
	want := "{\n  \"Type\": \"com.apple.configuration.passcode.settings\",\n  \"Identifier\": \"com.acme.passcode.a1b2c3d4\",\n  \"Payload\": {\n    \"MinimumLength\": 8\n  }\n}"
	assert.Equal(t, want, profile)

	// But not to one the admin named.
	_, replaced = declarationWithUniqueIdentifier(mustParseJSON(fmt.Sprintf(passcode, "com.acme.passcode")), "Require a passcode of at least 8 characters, with the identifier com.acme.passcode.", "a1b2c3d4")
	assert.False(t, replaced)

	// A word, the declaration type, or part of a longer name in the instructions isn't one the admin named.
	for identifier, instructions := range map[string]string{ //nolint:gosec // Passcode policies, not credentials.
		"passcode": "Require a passcode of at least 8 characters",
		"com.apple.configuration.passcode.settings": "Write a com.apple.configuration.passcode.settings declaration requiring 8 characters",
		"com.apple.configuration.passcode":          "Write a com.apple.configuration.passcode.settings declaration requiring 8 characters",
		"configuration.passcode.settings":           "Write a com.apple.configuration.passcode.settings declaration requiring 8 characters",
	} {
		declaration = unique(fmt.Sprintf(passcode, identifier), instructions)
		assert.Equal(t, identifier+".a1b2c3d4", field(declaration, "Identifier").String, instructions)
	}
}

func TestDeclarationWithUserScope(t *testing.T) {
	schemas := testAppleSchemas(t)
	const calDav = `{"Type": "com.apple.configuration.account.caldav", "Identifier": "caldav", "Payload": {"HostName": "cal.acme.example"}}`
	scopeOf := func(profile string) jsjson.Value { return field(mustParseJSON(profile), "PayloadScope") }

	profile, notes := declarationWithUserScope(schemas, calDav, "", nil)
	assert.Equal(t, "User", scopeOf(profile).String)
	assert.Regexp(t, `label`, notes)
	assert.Regexp(t, `user channel`, notes)
	assert.Regexp(t, `one user per Mac`, notes)
	assert.Less(t, strings.Index(profile, "PayloadScope"), strings.Index(profile, "Payload\""), "after Type and Identifier")

	// With who gets it and how to scope it, when the model only names the channel.
	_, notes = declarationWithUserScope(schemas, calDav, "Install this through the user channel.", nil)
	assert.Regexp(t, `one user per Mac`, notes)
	assert.Regexp(t, `label`, notes)

	// Or doesn't name the channel.
	_, notes = declarationWithUserScope(schemas, calDav, "It reaches one user per Mac, so scope it with a label.", nil)
	assert.Regexp(t, `user channel`, notes)

	// In place of another scope, which would deliver it to the device channel.
	profile, _ = declarationWithUserScope(schemas, strings.Replace(calDav, `"Payload"`, `"PayloadScope": "System", "Payload"`, 1), "", nil)
	assert.Equal(t, "User", scopeOf(profile).String)

	// But not when the request names only iPhones or iPads, where Fleet fails a User-scoped declaration.
	profile, notes = declarationWithUserScope(schemas, calDav, "", applePlatformsNamed("Add our CardDAV server cal.acme.example on iPhones"))
	assert.Equal(t, jsjson.Null, scopeOf(profile).Kind)
	assert.NotRegexp(t, `label`, notes)
}

func TestMobileconfigUserScope(t *testing.T) {
	schemas := testAppleSchemas(t)
	webClip := `{"payloadType": "com.apple.webClip.managed", "settings": {"URL": "https://help.example.com", "Label": "IT Help"}}`
	scope := func(payloads, settings, instructions string) (jsjson.Value, string, string) {
		return mobileconfigUserScope(schemas, mustParseJSON(payloads).Items, mustParseJSON(settings), "", applePlatformsNamed(instructions))
	}

	settings, notes, reason := scope(`[`+webClip+`]`, `{}`, "Add a web clip for our IT help portal for every user on our Macs")
	assert.Empty(t, reason)
	assert.Equal(t, "User", field(settings, "PayloadScope").String)
	assert.Regexp(t, `one user per Mac`, notes)
	assert.Regexp(t, `label`, notes)

	// In place of another scope, beside a payload that installs on either channel.
	settings, _, _ = scope(`[`+webClip+`, {"payloadType": "com.apple.applicationaccess", "settings": {"allowCamera": false}}]`, `{"PayloadScope": "System"}`, "")
	assert.Equal(t, "User", field(settings, "PayloadScope").String)

	// But not when the request names only iPhones or iPads, where a web clip installs on the device channel.
	settings, notes, _ = scope(`[`+webClip+`]`, `{}`, "Add a web clip for our IT help portal on iPhones")
	assert.Equal(t, jsjson.Null, field(settings, "PayloadScope").Kind)
	assert.NotRegexp(t, `label`, notes)

	// A payload Apple only installs on the device channel can't share the profile, whether by its type or by the
	// com.apple.MCX entry its settings come from.
	_, _, reason = scope(`[`+webClip+`, {"payloadType": "com.apple.screensaver", "settings": {"moduleName": "Flurry", "idleTime": 600}}]`, `{}`, "")
	assert.Equal(t, "On a Mac, Apple installs Web Clip only for one user and Screensaver only for the whole Mac, so they can't share a profile. Generate each one on its own.", reason)
	_, _, reason = scope(`[`+webClip+`, {"payloadType": "com.apple.MCX", "settings": {"timeServer": "time.example.com"}}]`, `{}`, "")
	assert.Equal(t, "On a Mac, Apple installs Web Clip only for one user and Time Server only for the whole Mac, so they can't share a profile. Generate each one on its own.", reason)

	// With who gets it and how to scope it, when the model only names the channel.
	_, notes, _ = mobileconfigUserScope(schemas, mustParseJSON(`[`+webClip+`]`).Items, jsjson.NewObject(), "Install this through the user channel.", nil)
	assert.Regexp(t, `one user per Mac`, notes)
	assert.Regexp(t, `label`, notes)
}

func TestEraseWarning(t *testing.T) {
	warning := regexp.MustCompile(`^iPhones and iPads erase all of their data after 10 failed passcode attempts\. Macs lock instead\.$`)
	assert.Regexp(t, warning, eraseWarning(ProfileTypeDDM, `{"Type": "com.apple.configuration.passcode.settings", "Identifier": "com.example.passcode", "Payload": {"MinimumLength": 6, "MaximumFailedAttempts": 10}}`))
	built := buildTestMobileconfig(t, `[{"payloadType": "com.apple.mobiledevice.passwordpolicy", "settings": {"minLength": 6, "maxFailedAttempts": 10}}]`, "")
	assert.Regexp(t, warning, eraseWarning(ProfileTypeMobileconfig, built.Profile))

	// But not for a passcode policy without one.
	assert.Empty(t, eraseWarning(ProfileTypeDDM, `{"Type": "com.apple.configuration.passcode.settings", "Identifier": "com.example.passcode", "Payload": {"MinimumLength": 6}}`))
	built = buildTestMobileconfig(t, `[{"payloadType": "com.apple.mobiledevice.passwordpolicy", "settings": {"minLength": 6}}]`, "")
	assert.Empty(t, eraseWarning(ProfileTypeMobileconfig, built.Profile))
}
