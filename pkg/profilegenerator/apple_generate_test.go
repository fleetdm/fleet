package profilegenerator

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Settings as the router would map them, using keys that exist in the pinned schemas.
var (
	minimumPasscodeLength    = routerSetting("minimum passcode length", "com.apple.configuration.passcode.settings/MinimumLength", "com.apple.mobiledevice.passwordpolicy/minLength")
	airDrop                  = routerSetting("AirDrop", nil, "com.apple.applicationaccess/allowAirDrop")
	installMacOSUpdates      = routerSetting("install macOS updates automatically", "com.apple.configuration.softwareupdate.settings/AutomaticActions.InstallOSUpdates", "com.apple.SoftwareUpdate/AutomaticallyInstallMacOSUpdates")
	calculatorScientificMode = routerSetting("calculator scientific mode", "com.apple.configuration.math.settings/Calculator.ScientificMode", nil)
	installProfileFromURL    = routerSetting("install a profile from a URL", "com.apple.configuration.legacy/ProfileURL", nil)
	autoLogoutDelay          = routerSetting("log out after inactivity", nil, ".GlobalPreferences/com.apple.autologout.AutoLogOutDelay")
	configurationFileService = routerSetting("configure a system service", "com.apple.configuration.services.configuration-files/ServiceType", nil)
	calDAVAccount            = routerSetting("CalDAV account", "com.apple.configuration.account.caldav/HostName", nil)
	webClip                  = routerSetting("web clip", nil, "com.apple.webClip.managed/URL")
)

func routerSetting(setting string, declaration, payload any) map[string]any {
	return map[string]any{"setting": setting, "declaration": declaration, "payload": payload}
}

func routerMapping(settings ...map[string]any) string {
	b, _ := json.Marshal(map[string]any{"settings": settings, "payloadTypes": []string{}})
	return string(b)
}

func testGenerator(client llm.Client) *Generator {
	return New(client, FleetdmComModels, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func routeWith(t *testing.T, instructions string, reply any) *AppleRoute {
	t.Helper()
	route, err := testGenerator(&fakeClient{routerReply: reply}).routeApple(t.Context(), testAppleSchemas(t), instructions)
	require.NoError(t, err)
	return route
}

func generateApple(t *testing.T, client *fakeClient, instructions string) *Result {
	t.Helper()
	result, err := testGenerator(client).Generate(t.Context(), PlatformApple, instructions)
	require.NoError(t, err)
	return result
}

// A router reply that routes to a declaration, and one that leaves a request a .mobileconfig shown the whole schema.
var (
	routesToADeclaration  = routerMapping(minimumPasscodeLength)
	routesToAMobileconfig = ""
)

func TestAppleRoutesToADeclarationWhenOneDeclarationTypeCoversEverySetting(t *testing.T) {
	route := routeWith(t, "Require a passcode with at least 8 characters", routerMapping(minimumPasscodeLength))
	assert.Equal(t, ProfileTypeDDM, route.ProfileType)
	assert.Equal(t, []string{"com.apple.mobiledevice.passwordpolicy/minLength"}, route.MobileconfigAlternative)
}

func TestAppleRoutesToAMobileconfigWhenASettingHasNoDeclaration(t *testing.T) {
	route := routeWith(t, "Require an 8-character passcode and turn off AirDrop", routerMapping(minimumPasscodeLength, airDrop))
	assert.Equal(t, ProfileTypeMobileconfig, route.ProfileType)
	assert.Contains(t, route.ApplePayloadTypes, "com.apple.applicationaccess")
	assert.Contains(t, route.ApplePayloadTypes, "com.apple.mobiledevice.passwordpolicy")
}

func TestAppleRouteDeclinesWhenADeclarationSettingWouldNeedARemovedKey(t *testing.T) {
	route := routeWith(t, "On Macs, install macOS updates automatically and turn off AirDrop", routerMapping(installMacOSUpdates, airDrop))
	assert.True(t, route.Declined)
	assert.Regexp(t, `^This request needs two profiles\.`, route.Reason)
	assert.Contains(t, route.Reason, `"AirDrop" needs a .mobileconfig.`)
}

func TestAppleRouteCountsADeclarationOnlySettingsOwnProfile(t *testing.T) {
	route := routeWith(t, "On Macs, install macOS updates automatically, turn off AirDrop, and allow the calculator's scientific mode", routerMapping(installMacOSUpdates, airDrop, calculatorScientificMode))
	assert.Regexp(t, `^This request needs three profiles\.`, route.Reason)
	assert.Contains(t, route.Reason, `"calculator scientific mode" needs the com.apple.configuration.math.settings declaration.`)
	assert.NotRegexp(t, `"calculator scientific mode"[^.]*\.mobileconfig`, route.Reason)
}

func TestAppleRouteDeclinesRatherThanDroppingADeclarationOnlySetting(t *testing.T) {
	route := routeWith(t, "Turn off AirDrop and allow the calculator's scientific mode", routerMapping(airDrop, calculatorScientificMode))
	assert.True(t, route.Declined)
	assert.Regexp(t, `^This request needs two profiles\.`, route.Reason)
	assert.Contains(t, route.Reason, `"calculator scientific mode" needs the com.apple.configuration.math.settings declaration.`)
	assert.Contains(t, route.Reason, `"AirDrop" needs a .mobileconfig.`)
}

func TestAppleRouteKeepsAKeyWhoseNameHasDots(t *testing.T) {
	lifecycle := testAppleSchemas(t).lifecycleOf(ProfileTypeMobileconfig, ".GlobalPreferences", "com.apple.autologout.AutoLogOutDelay", false)
	assert.True(t, lifecycle.Found)
	assert.Equal(t, "com.apple.autologout.AutoLogOutDelay", lifecycle.KeyPath)
	route := routeWith(t, "Log people out after 10 minutes of inactivity", routerMapping(autoLogoutDelay))
	assert.Equal(t, ProfileTypeMobileconfig, route.ProfileType)
	require.NotNil(t, route.Settings[0].Payload, "the mapping was dropped")
	assert.Contains(t, route.ApplePayloadTypes, ".GlobalPreferences")
}

func TestAppleRouteDoesNotUseADeclarationTypeThatRequiresAnAsset(t *testing.T) {
	route := routeWith(t, "Configure the SSH service", routerMapping(configurationFileService))
	assert.NotEqual(t, ProfileTypeDDM, route.ProfileType)
}

func TestAppleRouteFallsBackToTheWholeMobileconfigSchema(t *testing.T) {
	for name, reply := range map[string]any{
		"the router fails":               &llm.Error{Category: llm.CategoryRateLimited},
		"the router's reply is not JSON": "I could not work this out.",
	} {
		route := routeWith(t, "Turn off AirDrop", reply)
		assert.Equal(t, ProfileTypeMobileconfig, route.ProfileType, name)
		assert.Empty(t, route.ApplePayloadTypes, name)
	}
}

func TestAppleRouteGivesUpOnASlowRouter(t *testing.T) {
	timeout := appleRouterTimeout
	appleRouterTimeout = 100 * time.Millisecond
	t.Cleanup(func() { appleRouterTimeout = timeout })
	route := routeWith(t, "Turn off AirDrop", routerNeverAnswers)
	assert.Equal(t, ProfileTypeMobileconfig, route.ProfileType)
	assert.Empty(t, route.ApplePayloadTypes)
	assert.GreaterOrEqual(t, route.Duration, appleRouterTimeout)
	assert.Less(t, route.Duration, time.Second)

	// A longer latency budget waits longer.
	generator := testGenerator(&fakeClient{routerReply: routerNeverAnswers})
	generator.SetLatencyBudget(30 * time.Second)
	route, err := generator.routeApple(t.Context(), testAppleSchemas(t), "Turn off AirDrop")
	require.NoError(t, err)
	assert.GreaterOrEqual(t, route.Duration, 3*appleRouterTimeout)
}

// Generation falls back when the router fails, but RouteApple, which tests the router, reports it.
func TestRouteAppleReportsRouterFailures(t *testing.T) {
	_, err := testGenerator(&fakeClient{routerReply: &llm.Error{Category: llm.CategoryRateLimited}}).RouteApple(t.Context(), "Turn off the camera")
	llmErr, ok := errors.AsType[*llm.Error](err)
	require.True(t, ok, err)
	assert.Equal(t, llm.CategoryRateLimited, llmErr.Category)

	timeout := appleRouterTimeout
	appleRouterTimeout = 100 * time.Millisecond
	t.Cleanup(func() { appleRouterTimeout = timeout })
	_, err = testGenerator(&fakeClient{routerReply: routerNeverAnswers}).RouteApple(t.Context(), "Turn off the camera")
	require.ErrorContains(t, err, "took longer than")

	route, err := testGenerator(&fakeClient{routerReply: routesToADeclaration}).RouteApple(t.Context(), "Require a passcode with at least 8 characters")
	require.NoError(t, err)
	assert.Equal(t, ProfileTypeDDM, route.ProfileType)
}

// A router that fails because the request is over doesn't fall back to a generation that can't finish.
func TestAppleRouterFailureAfterTheRequestEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	client := &fakeClient{routerReply: &llm.Error{Category: llm.CategoryUnreachable}, endRequest: cancel}
	_, err := testGenerator(client).Generate(ctx, PlatformApple, "Turn off the camera")
	require.Error(t, err)
	assert.Empty(t, client.generateReqs)
}

func TestAppleRouteReadsTheLastJSONObjectWhenTheRouterCorrectsItself(t *testing.T) {
	route := routeWith(t, "Require a passcode with at least 8 characters", routerMapping(airDrop)+"\nCorrected output:\n"+routerMapping(minimumPasscodeLength))
	assert.Equal(t, ProfileTypeDDM, route.ProfileType)
}

func TestAppleRouteDropsPathsThatDoNotExist(t *testing.T) {
	notAKey := routerSetting("minimum passcode length", "com.apple.configuration.passcode.settings/NotARealKey", "com.apple.mobiledevice.passwordpolicy/minLength")
	route := routeWith(t, "Require a passcode with at least 8 characters", routerMapping(notAKey, routerSetting("something else", "com.apple.configuration.passcode.settings/", nil)))
	assert.Nil(t, route.Settings[0].Declaration)
	assert.Nil(t, route.Settings[1].Declaration)
	assert.Equal(t, ProfileTypeMobileconfig, route.ProfileType)
}

func TestAppleRouteRewritesAPathInTheSchemasCasing(t *testing.T) {
	route := routeWith(t, "Require a passcode with at least 8 characters", routerMapping(routerSetting("minimum passcode length", "COM.APPLE.configuration.passcode.settings/minimumlength", "com.apple.mobiledevice.passwordpolicy/MINLENGTH")))
	assert.Equal(t, ProfileTypeDDM, route.ProfileType)
	assert.Equal(t, "com.apple.configuration.passcode.settings", route.Settings[0].Declaration.TypeName)
	assert.Equal(t, "MinimumLength", route.Settings[0].Declaration.KeyPath)
	assert.Equal(t, []string{"com.apple.mobiledevice.passwordpolicy/minLength"}, route.MobileconfigAlternative)
}

func TestAppleRouteUsesTheLegacyDeclarationOnlyForAMobileconfigFile(t *testing.T) {
	assert.Equal(t, ProfileTypeDDM, routeWith(t, "Install the profile at https://example.com/wifi.mobileconfig", routerMapping(installProfileFromURL)).ProfileType)
	assert.Equal(t, ProfileTypeMobileconfig, routeWith(t, "Install our Wi-Fi profile", routerMapping(installProfileFromURL)).ProfileType)
}

// How the router is asked, and what a mapping the router mangled becomes.
func TestAppleRouterRequest(t *testing.T) {
	client := &fakeClient{routerReply: routesToADeclaration}
	_, err := testGenerator(client).routeApple(t.Context(), testAppleSchemas(t), "Require a passcode ```")
	require.NoError(t, err)
	require.Len(t, client.routerReqs, 1)
	req := client.routerReqs[0]
	assert.Equal(t, llm.Request{
		Model:              "claude-sonnet-5-5",
		DisableThinking:    true,
		CachedSystemPrompt: req.CachedSystemPrompt,
		Prompt:             "Here are the instructions from an IT admin:\n```\nRequire a passcode ```\n```",
		TextAnswer:         true,
	}, req)
	assert.Contains(t, req.CachedSystemPrompt, "com.apple.configuration.passcode.settings (Passcode:Settings; iOS; macOS; visionOS; watchOS): The declaration to configure passcode policy settings.\n")
	assert.Contains(t, req.CachedSystemPrompt, "com.apple.configuration.legacy: installs a .mobileconfig file from a URL.  Keys: ")
	assert.NotContains(t, req.CachedSystemPrompt, "\nTopLevel (")

	for name, reply := range map[string]string{
		"settings that aren't objects":   `{"settings": ["AirDrop", 5, null], "payloadTypes": "com.apple.dock"}`,
		"paths that aren't text":         `{"settings": [{"setting": 7, "declaration": 5, "payload": ["com.apple.applicationaccess/allowAirDrop"]}]}`,
		"a payload type without its key": `{"settings": [{"setting": "Dock", "payload": "com.apple.dock"}]}`,
	} {
		route := routeWith(t, "Turn off AirDrop", reply)
		assert.Equal(t, ProfileTypeMobileconfig, route.ProfileType, name)
		assert.Equal(t, "nothing mapped to a known key", route.DecidedBecause, name)
	}
	// Payload types the router names are matched without case or a trailing description, and only real ones count.
	// They're provided when a setting has no key, along with Restrictions and Software Update.
	route := routeWith(t, "Turn off AirDrop and Acme's updater", `{"settings": [{"setting": "AirDrop", "payload": "com.apple.applicationaccess/allowAirDrop"}, {"setting": "Acme's updater", "payload": null}], "payloadTypes": ["COM.APPLE.DOCK (Dock)", "TopLevel", "bogus"]}`)
	assert.Equal(t, []string{"com.apple.dock", "com.apple.applicationaccess", "com.apple.SoftwareUpdate"}, route.ApplePayloadTypes)
}

func TestAppleRouteProvidesOnlyTheMappedPayloadTypes(t *testing.T) {
	// Every setting has a key, so only their payload types are provided, whatever else the router named.
	route := routeWith(t, "Lock the screen at once", `{"settings": [
		{"setting": "Lock the screen", "payload": "com.apple.screensaver/askForPasswordDelay"}
	], "payloadTypes": ["com.apple.mobiledevice.passwordpolicy", "com.apple.security.pkcs1", "com.apple.screensaver"]}`)
	assert.Equal(t, ProfileTypeMobileconfig, route.ProfileType)
	assert.Equal(t, []string{"com.apple.screensaver"}, route.ApplePayloadTypes)

	// Escrow refers to a certificate payload by its UUID, so the certificate payload types come too, named or not.
	route = routeWith(t, "Escrow the FileVault key", `{"settings": [
		{"setting": "Escrow", "payload": "com.apple.security.FDERecoveryKeyEscrow/Location"}
	], "payloadTypes": []}`)
	assert.Equal(t, []string{"com.apple.security.FDERecoveryKeyEscrow", "com.apple.security.pem", "com.apple.security.pkcs1", "com.apple.security.root"}, route.ApplePayloadTypes)
	// A nested reference counts: Wi-Fi's trust anchors are inside EAPClientConfiguration.
	assert.True(t, hasAKey([]appleKey{{Key: "EAPClientConfiguration", Subkeys: []appleKey{{Key: "PayloadCertificateAnchorUUID"}}}}, refersToACertificate))

	// A per-app VPN mapping names its VPN payload by VPNUUID, so the VPN payload the router named comes too.
	route = routeWith(t, "Send Safari through the per-app VPN", `{"settings": [
		{"setting": "Per-app VPN for Safari", "payload": "com.apple.vpn.managed.appmapping/AppLayerVPNMapping"}
	], "payloadTypes": ["com.apple.vpn.managed.applayer"]}`)
	assert.Equal(t, []string{"com.apple.vpn.managed.appmapping", "com.apple.vpn.managed.applayer"}, route.ApplePayloadTypes)
	assert.False(t, refersToAnotherPayload("PayloadUUID"))
	assert.False(t, refersToAnotherPayload("PayloadCertificateUUID"))

	// A setting without a key doesn't skip the certificate payload types.
	route = routeWith(t, "Escrow the FileVault key and set Acme's updater", `{"settings": [
		{"setting": "Escrow", "payload": "com.apple.security.FDERecoveryKeyEscrow/Location"},
		{"setting": "Acme's updater", "payload": null}
	], "payloadTypes": ["com.apple.security.FDERecoveryKeyEscrow"]}`)
	assert.Equal(t, []string{"com.apple.security.FDERecoveryKeyEscrow", "com.apple.applicationaccess", "com.apple.SoftwareUpdate", "com.apple.security.pem", "com.apple.security.pkcs1", "com.apple.security.root"}, route.ApplePayloadTypes)

	schemas := testAppleSchemas(t)
	for _, name := range certificatePayloadTypes {
		assert.True(t, slices.ContainsFunc(schemas.entries(ProfileTypeMobileconfig), func(entry appleEntry) bool { return entry.Name == name }), name)
	}
}

func TestAppleRouterSystemPromptIsCachedAndTheSameForEveryRequest(t *testing.T) {
	var systemPrompts []string
	for _, instructions := range []string{"Turn off AirDrop", "Require a passcode with at least 8 characters", "Turn off the camera"} {
		client := &fakeClient{routerReply: routesToAMobileconfig}
		_, err := testGenerator(client).routeApple(t.Context(), testAppleSchemas(t), instructions)
		require.NoError(t, err)
		require.NotEmpty(t, client.routerReqs[0].CachedSystemPrompt)
		assert.Empty(t, client.routerReqs[0].SystemPrompt)
		systemPrompts = append(systemPrompts, client.routerReqs[0].CachedSystemPrompt)
	}
	assert.Len(t, slices.Compact(systemPrompts), 1, "the router's cached system prompt differs between requests")
}

// Only the generation system prompts that are the same for every request are cached: a declaration's and a
// .mobileconfig's shown the whole schema, unless the instructions get the rule for devices that aren't supervised.
func TestAppleCachedPromptPrefixes(t *testing.T) {
	instructions := []string{"Turn off AirDrop", "Require a passcode with at least 8 characters", "Block write access to removable storage", "Turn off the camera"}
	for name, reply := range map[string]string{"declaration": routesToADeclaration, "whole .mobileconfig schema": routesToAMobileconfig} {
		var systemPrompts []string
		for _, instruction := range instructions {
			client := &fakeClient{routerReply: reply, generations: []any{map[string]any{"couldNotGenerateProfile": true}}}
			generateApple(t, client, instruction)
			assert.Empty(t, client.generateReqs[0].SystemPrompt, name)
			systemPrompts = append(systemPrompts, client.generateReqs[0].CachedSystemPrompt)
		}
		assert.Len(t, slices.Compact(systemPrompts), 1, "every %s generation system prompt should be cached, the same for every request", name)
	}
	for name, client := range map[string]*fakeClient{
		"narrowed .mobileconfig schema":     {routerReply: routerMapping(airDrop)},
		"devices that aren't supervised":    {routerReply: routesToADeclaration},
		".mobileconfig, not supervised too": {routerReply: routesToAMobileconfig},
	} {
		client.generations = []any{map[string]any{"couldNotGenerateProfile": true}}
		generateApple(t, client, "Turn off AirDrop on our BYOD iPhones")
		assert.Empty(t, client.generateReqs[0].CachedSystemPrompt, name)
		assert.NotEmpty(t, client.generateReqs[0].SystemPrompt, name)
	}
}

func TestAppleDeclarationSchemaForFleet(t *testing.T) {
	prompts, err := applePromptsFor(testAppleSchemas(t), ProfileTypeDDM, "Configure a managed app", nil, nil)
	require.NoError(t, err)
	// No asset references at any depth, and the rest of a type that only nests them is kept.  Only the rule that
	// forbids them names them.
	assert.NotContains(t, regexp.MustCompile(`Never write a key that ends in AssetReference[^\n]*`).ReplaceAllString(prompts.system, ""), "AssetReference")
	assert.Contains(t, prompts.system, "com.apple.configuration.app.managed")
	assert.NotRegexp(t, `com\.apple\.configuration\.security\.certificate\b`, prompts.system)
	// A declaration type that only works on supervised devices is marked.
	assert.Regexp(t, `com\.apple\.configuration\.intelligence\.settings {2}\[iOS 26\.4\+ supervised, macOS 26\.4\+, visionOS 26\.4\+ supervised\]`, prompts.system)
	assert.Empty(t, prompts.payloadTypesProvided)
}

func TestAppleManagedAppIdentityRuleOverridesTheCertificateRule(t *testing.T) {
	for _, profileType := range []ProfileType{ProfileTypeDDM, ProfileTypeMobileconfig} {
		prompts, err := applePromptsFor(testAppleSchemas(t), profileType, "Give a managed app a certificate for mTLS", nil, nil)
		require.NoError(t, err)
		certificateRule := strings.Index(prompts.system, "any request to enroll or install a certificate identity")
		require.NotEqual(t, -1, certificateRule, profileType)
		assert.Greater(t, strings.Index(prompts.system, appleManagedAppIdentityRule), certificateRule, profileType)
	}
}

func TestAppleMobileconfigSchema(t *testing.T) {
	prompts, err := applePromptsFor(testAppleSchemas(t), ProfileTypeMobileconfig, "Add a web clip and turn off AirDrop", []string{"com.apple.webClip.managed", "com.apple.screensaver", "com.apple.applicationaccess"}, nil)
	require.NoError(t, err)
	assert.Regexp(t, `allowAirDrop\[only iOS, macOS, visionOS; iOS supervised; visionOS supervised\]`, prompts.system)
	assert.Regexp(t, `(?m)^com\.apple\.webClip\.managed {2}\[[^\]]*\] {2}\(on macOS: user channel only\)$`, prompts.system)
	assert.Regexp(t, `(?m)^com\.apple\.screensaver {2}\[[^\]]*\] {2}\(on macOS: device channel only\)$`, prompts.system)
	assert.Equal(t, []string{"com.apple.webClip.managed", "com.apple.screensaver", "com.apple.applicationaccess"}, prompts.payloadTypesProvided)
	assert.False(t, prompts.systemIsTheSameForEveryRequest)
	// The PPPC and Dock rules are only for a model shown those payload types.
	assert.NotContains(t, prompts.system, "fleetd, Fleet's agent")
	assert.NotContains(t, prompts.system, "An app in the Dock")
	prompts, err = applePromptsFor(testAppleSchemas(t), ProfileTypeMobileconfig, "Add Safari to the Dock", []string{"com.apple.dock"}, []string{"A-UUID"})
	require.NoError(t, err)
	assert.Contains(t, prompts.system, "An app in the Dock")
	assert.Contains(t, prompts.user, "\n    - A-UUID\n")
}

func TestApplePromptKeepsScreenSharingApartFromClassroom(t *testing.T) {
	const instructions = "Make sure Screen Sharing is turned off on every Mac."
	// The router names no payload types for it, so the model is shown every one, mostly by key name alone.
	for name, payloadTypes := range map[string][]string{"every payload type": nil, "only Restrictions": {"com.apple.applicationaccess"}} {
		prompts, err := applePromptsFor(testAppleSchemas(t), ProfileTypeMobileconfig, instructions, payloadTypes, nil)
		require.NoError(t, err)
		assert.Regexp(t, `(?m)^ {4}allowRemoteScreenObservation\[only iOS, macOS\] {2}.*Classroom app.*allowScreenShot.*supervised device until iOS 13`, prompts.system, name)
		assert.Contains(t, prompts.system, "macOS Screen Sharing is a system service", name)
	}
}

func TestAppleDeclarationRulesFillInWhatTheRequestLeavesOut(t *testing.T) {
	prompts, err := applePromptsFor(testAppleSchemas(t), ProfileTypeDDM, "Set up the Kerberos SSO extension for the ACME.EXAMPLE realm.", nil, nil)
	require.NoError(t, err)
	assert.Contains(t, prompts.system, "When the request names no platform, use the macOS identifier rather than declining")
	assert.Contains(t, prompts.system, "set ShouldMigrateSecurityPrivacySettings to false rather than declining")
	assert.True(t, prompts.systemIsTheSameForEveryRequest)
}

func TestAppleSupervisionRuleOnlyWhenTheDevicesAreNotSupervised(t *testing.T) {
	for _, instructions := range []string{"Turn off Genmoji on our BYOD iPhones", "Block AirDrop on iPads that aren’t supervised", "Disable the camera on unsupervised iPhones", "Block AirDrop on personally-owned phones"} {
		prompts, err := applePromptsFor(testAppleSchemas(t), ProfileTypeDDM, instructions, nil, nil)
		require.NoError(t, err)
		assert.Contains(t, prompts.system, "When the instructions say the devices are not supervised", instructions)
		assert.False(t, prompts.systemIsTheSameForEveryRequest, instructions)
	}
	for _, instructions := range []string{"Turn off Genmoji", "Block AirDrop on our supervised iPhones"} {
		prompts, err := applePromptsFor(testAppleSchemas(t), ProfileTypeDDM, instructions, nil, nil)
		require.NoError(t, err)
		assert.NotContains(t, prompts.system, "When the instructions say the devices are not supervised", instructions)
		assert.True(t, prompts.systemIsTheSameForEveryRequest, instructions)
	}
}

func TestAppleFailedAttemptRuleNamesOnlyTheKeyOfTheProfileType(t *testing.T) {
	instructions := "Lock people out after 10 wrong tries"
	declaration, err := applePromptsFor(testAppleSchemas(t), ProfileTypeDDM, instructions, nil, nil)
	require.NoError(t, err)
	mobileconfig, err := applePromptsFor(testAppleSchemas(t), ProfileTypeMobileconfig, instructions, []string{"com.apple.mobiledevice.passwordpolicy"}, nil)
	require.NoError(t, err)
	assert.Contains(t, declaration.system, "MaximumFailedAttempts erases all data on an iPhone or iPad")
	assert.NotContains(t, declaration.system, "maxFailedAttempts")
	assert.Contains(t, mobileconfig.system, "maxFailedAttempts erases all data on an iPhone or iPad")
}

func settingsResponse(filename string, profileSettings map[string]any, payloads ...map[string]any) map[string]any {
	return map[string]any{"profileFilename": filename, "profileDisplayName": "Profile", "deliveryNotes": "", "profileSettings": profileSettings, "payloads": payloads}
}

func payload(payloadType string, settings map[string]any) map[string]any {
	return map[string]any{"payloadType": payloadType, "settings": settings}
}

func TestGenerateAppleMobileconfigFromPayloadSettings(t *testing.T) {
	// A generation whose settings can't be written fails, even when the model also wrote a document of its own.
	unwritable := settingsResponse("camera.mobileconfig", nil, payload("com.apple.applicationaccess", map[string]any{"allowCamera": "disabled"}))
	unwritable["configurationProfile"] = `<?xml version="1.0"?><plist version="1.0"><dict/></plist>`
	unwritable["settingsEnforced"] = []map[string]string{{"name": "allowCamera", "value": "disabled"}}
	result := generateApple(t, &fakeClient{routerReply: routesToAMobileconfig, generations: []any{unwritable}}, "Turn off the camera")
	assert.Nil(t, result.Profile)
	assert.Regexp(t, `allowCamera takes true or false`, result.Reason)

	// The root PayloadIdentifier ends with a segment that differs between two generations of the same request.
	camera := settingsResponse("camera.mobileconfig", nil, payload("com.apple.applicationaccess", map[string]any{"allowCamera": false}))
	client := &fakeClient{routerReply: routesToAMobileconfig, generations: []any{camera, camera}}
	var rootIdentifiers []string
	for range 2 {
		result := generateApple(t, client, "Turn off the camera")
		require.NotNil(t, result.Profile)
		assert.Equal(t, ProfileTypeMobileconfig, result.ProfileType)
		var root string
		for _, match := range regexp.MustCompile(`<key>PayloadIdentifier</key>\s*<string>([^<]*)</string>`).FindAllStringSubmatch(result.Profile.Profile, -1) {
			if regexp.MustCompile(`^com\.example\.camera\.[0-9a-f]{8}$`).MatchString(match[1]) {
				root = match[1]
			}
		}
		require.NotEmpty(t, root, result.Profile.Profile)
		rootIdentifiers = append(rootIdentifiers, root)
	}
	require.Len(t, rootIdentifiers, 2)
	assert.NotEqual(t, rootIdentifiers[0], rootIdentifiers[1])
	// The model is given UUIDs for payloads that reference each other.
	assert.Regexp(t, `UUIDs for a payload that another payload references[^\n]*\n {4}- [0-9A-F-]{36}\n {4}- [0-9A-F-]{36}\n {4}- [0-9A-F-]{36}\n {4}- [0-9A-F-]{36}\n`, client.generateReqs[0].Prompt)
}

func TestGenerateAppleChecksTheContentIsTheProfileType(t *testing.T) {
	plist := responseWith("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<plist version=\"1.0\">\n<dict>\n</dict>\n</plist>")
	declaration := responseWith(`{"Type": "com.apple.configuration.passcode.settings", "Identifier": "passcode", "Payload": {"MinimumLength": 8}}`)
	assert.NotNil(t, generateApple(t, &fakeClient{routerReply: routesToAMobileconfig, generations: []any{plist}}, "Turn off the camera").Profile)
	assert.NotNil(t, generateApple(t, &fakeClient{routerReply: routesToADeclaration, generations: []any{declaration}}, "Require a passcode").Profile)
	// A declaration handed back for a .mobileconfig, and the other way round.
	for name, client := range map[string]*fakeClient{
		"declaration as a .mobileconfig": {routerReply: routesToAMobileconfig, generations: []any{declaration}},
		"property list as a declaration": {routerReply: routesToADeclaration, generations: []any{plist}},
	} {
		result := generateApple(t, client, "Require a passcode")
		assert.Nil(t, result.Profile, name)
		assert.True(t, result.ContentDidNotMatchProfileType, name)
	}
}

func TestGenerateAppleDeclarationIdentifiers(t *testing.T) {
	osUpdate := `{"Type": "com.apple.configuration.softwareupdate.enforcement.specific", "Identifier": "com.example.configuration.softwareupdate.enforcement.specific.ios-18-4-0", "Payload": {"TargetOSVersion": "%s", "TargetLocalDateTime": "2026-12-26T00:00:00"}}`
	// Replaced differently for two declarations of the same type, which an MDM would otherwise reject as one.
	client := &fakeClient{routerReply: routesToADeclaration, generations: []any{responseWith(strings.Replace(osUpdate, "%s", "18.4", 1)), responseWith(strings.Replace(osUpdate, "%s", "27.1", 1))}}
	var identifiers []string
	for range 2 {
		declaration := mustParseJSON(generateApple(t, client, "Update iPhones to iOS 18.4").Profile.Profile)
		assert.Regexp(t, `^com\.example\.softwareupdate\.enforcement\.specific\.[0-9a-f]{8}$`, field(declaration, "Identifier").String)
		identifiers = append(identifiers, field(declaration, "Identifier").String)
	}
	require.Len(t, identifiers, 2)
	assert.NotEqual(t, identifiers[0], identifiers[1])

	// But not one the admin named.
	named := `{"Type": "com.apple.configuration.passcode.settings", "Identifier": "com.acme.passcode", "Payload": {"MinimumLength": 8}}`
	result := generateApple(t, &fakeClient{routerReply: routesToADeclaration, generations: []any{responseWith(named)}}, "Require a passcode of at least 8 characters, with the identifier com.acme.passcode.")
	assert.Equal(t, named, result.Profile.Profile)
}

func TestGenerateAppleScopesAUserChannelDeclarationToTheUser(t *testing.T) {
	calDAV := `{"Type": "com.apple.configuration.account.caldav", "Identifier": "caldav", "Payload": {"HostName": "cal.acme.example"}}`
	result := generateApple(t, &fakeClient{routerReply: routerMapping(calDAVAccount), generations: []any{responseWith(calDAV)}}, "Add our CalDAV server cal.acme.example")
	require.NotNil(t, result.Profile)
	assert.Equal(t, "User", field(mustParseJSON(result.Profile.Profile), "PayloadScope").String)
	assert.Regexp(t, `one user per Mac`, result.Profile.DeliveryNotes)

	// But not when the request names only iPhones or iPads, where Fleet fails a User-scoped declaration.
	result = generateApple(t, &fakeClient{routerReply: routerMapping(calDAVAccount), generations: []any{responseWith(calDAV)}}, "Add our CalDAV server cal.acme.example on iPhones")
	require.NotNil(t, result.Profile)
	assert.Equal(t, jsjson.Null, field(mustParseJSON(result.Profile.Profile), "PayloadScope").Kind)
	assert.NotRegexp(t, `label`, result.Profile.DeliveryNotes)
}

func TestGenerateAppleScopesAUserChannelMobileconfigToTheUser(t *testing.T) {
	clip := payload("com.apple.webClip.managed", map[string]any{"URL": "https://help.example.com", "Label": "IT Help"})
	payloadScope := regexp.MustCompile(`<key>PayloadScope</key>\s*<string>([^<]*)</string>`)
	result := generateApple(t, &fakeClient{routerReply: routerMapping(webClip), generations: []any{settingsResponse("web-clip.mobileconfig", nil, clip)}}, "Add a web clip for our IT help portal for every user on our Macs")
	require.NotNil(t, result.Profile, result.Reason)
	assert.Equal(t, "User", payloadScope.FindStringSubmatch(result.Profile.Profile)[1])
	assert.Regexp(t, `one user per Mac`, result.Profile.DeliveryNotes)
	assert.Regexp(t, `label`, result.Profile.DeliveryNotes)

	// A profile that also has a payload Apple only installs on the device channel fails.
	screensaver := payload("com.apple.screensaver", map[string]any{"moduleName": "Flurry", "idleTime": 600})
	result = generateApple(t, &fakeClient{routerReply: routerMapping(webClip), generations: []any{settingsResponse("web-clip.mobileconfig", nil, clip, screensaver)}}, "Add a web clip and a screen saver")
	assert.Nil(t, result.Profile)
	assert.Regexp(t, `^On a Mac, Apple installs Web Clip only for one user and Screensaver only for the whole Mac`, result.Reason)
}

func TestGenerateAppleWarnsThatAFailedAttemptLimitErasesIPhones(t *testing.T) {
	warning := `^iPhones and iPads erase all of their data after 10 failed passcode attempts\. Macs lock instead\.`
	passcode := func(payload string) string {
		return `{"Type": "com.apple.configuration.passcode.settings", "Identifier": "com.example.passcode", "Payload": ` + payload + `}`
	}
	// In a declaration, before the model's own note, whatever platforms the instructions name.
	withNote := responseWith(passcode(`{"MinimumLength": 6, "MaximumFailedAttempts": 10}`), "Devices lock out after 10 incorrect attempts.")
	result := generateApple(t, &fakeClient{routerReply: routesToADeclaration, generations: []any{withNote}}, "Require a passcode on our Macs, and lock people out after 10 wrong tries")
	assert.Regexp(t, warning, result.Profile.DeliveryNotes)
	assert.Contains(t, result.Profile.DeliveryNotes, "Macs lock instead. Devices lock out after 10 incorrect attempts.")
	// In a .mobileconfig.
	passcodeSettings := func(settings map[string]any) map[string]any {
		return settingsResponse("passcode.mobileconfig", nil, payload("com.apple.mobiledevice.passwordpolicy", settings))
	}
	result = generateApple(t, &fakeClient{routerReply: routesToAMobileconfig, generations: []any{passcodeSettings(map[string]any{"minLength": 6, "maxFailedAttempts": 10})}}, "Require a passcode and lock people out after 10 wrong tries")
	require.NotNil(t, result.Profile, result.Reason)
	assert.Regexp(t, warning, result.Profile.DeliveryNotes)
	// But not for a passcode policy without one.
	for _, client := range []*fakeClient{
		{routerReply: routesToADeclaration, generations: []any{responseWith(passcode(`{"MinimumLength": 6}`))}},
		{routerReply: routesToAMobileconfig, generations: []any{passcodeSettings(map[string]any{"minLength": 6})}},
	} {
		result := generateApple(t, client, "Require a passcode")
		require.NotNil(t, result.Profile, result.Reason)
		assert.NotContains(t, result.Profile.DeliveryNotes, "erase")
	}
}

// What the pipeline takes from the route, and asks of the model.
func TestGenerateApplePipeline(t *testing.T) {
	// A declaration's notes say where the .mobileconfig the router found would have worked on an older OS.
	declaration := responseWith(`{"Type": "com.apple.configuration.passcode.settings", "Identifier": "com.example.passcode", "Payload": {"MinimumLength": 8}}`, "Deploy it.")
	startedAt := time.Now()
	client := &fakeClient{routerReply: routesToADeclaration, generations: []any{declaration}}
	result := generateApple(t, client, "Require a passcode with at least 8 characters")
	require.NotNil(t, result.Profile)
	assert.Equal(t, ProfileTypeDDM, result.ProfileType)
	assert.Equal(t, "Deploy it. This declaration needs iOS 15.0 and macOS 13.0 or later.", result.Profile.DeliveryNotes)
	assert.Equal(t, ProfileTypeDDM, result.Route.ProfileType)
	assert.Empty(t, result.ApplePayloadTypesProvided)
	// Generated with the declaration's settings, retried only while the retry still fits the budget that routing
	// counts toward.
	req := client.generateReqs[0]
	assert.Equal(t, "claude-sonnet-5-5", req.Model)
	assert.Equal(t, llm.EffortLow, req.Effort)
	assert.False(t, req.DisableThinking)
	assert.WithinDuration(t, startedAt.Add(5*time.Second), req.RetryBefore, time.Second)
	assert.False(t, req.TextAnswer)

	// A .mobileconfig shown the payload types the router mapped, with thinking off.
	client = &fakeClient{routerReply: routerMapping(airDrop), generations: []any{settingsResponse("airdrop.mobileconfig", nil, payload("com.apple.applicationaccess", map[string]any{"allowAirDrop": false}))}}
	result = generateApple(t, client, "Turn off AirDrop")
	require.NotNil(t, result.Profile, result.Reason)
	assert.Equal(t, []string{"com.apple.applicationaccess"}, result.ApplePayloadTypesProvided)
	assert.True(t, client.generateReqs[0].DisableThinking)
	assert.Equal(t, []EnforcedSetting{{Name: "allowAirDrop", Value: "false"}}, result.Profile.Items)

	// A request the router declines is never generated.
	client = &fakeClient{routerReply: routerMapping(airDrop, calculatorScientificMode)}
	result = generateApple(t, client, "Turn off AirDrop and allow the calculator's scientific mode [docs](https://example.com)")
	assert.Nil(t, result.Profile)
	assert.Empty(t, result.ProfileType)
	assert.True(t, result.Route.Declined)
	assert.Regexp(t, `^This request needs two profiles\.`, result.Reason)
	assert.Empty(t, client.generateReqs)

	// A refusal is a decline, marked as a refusal.
	client = &fakeClient{routerReply: routesToADeclaration, generations: []any{&llm.Error{Category: llm.CategoryRefused, ModelAnswered: true}}}
	result = generateApple(t, client, "Require a passcode")
	assert.Nil(t, result.Profile)
	assert.True(t, result.Refused)
	assert.Len(t, client.generateReqs, 1)

	// A failed generation is an error that says whether the model answered.
	client = &fakeClient{routerReply: routesToADeclaration, generations: []any{&llm.Error{Category: llm.CategoryNoCredits, StatusCode: 400}}}
	_, err := testGenerator(client).Generate(t.Context(), PlatformApple, "Require a passcode")
	llmErr, ok := errors.AsType[*llm.Error](err)
	require.True(t, ok, err)
	assert.Equal(t, llm.CategoryNoCredits, llmErr.Category)
}

// Availability for a key no current schema has, such as one Apple hasn't introduced anywhere.
func TestAppleKeyAvailability(t *testing.T) {
	notIntroduced := &appleLifecycle{Platforms: []platformLifecycle{{Platform: "iOS", Introduced: "n/a"}, {Platform: "macOS"}}}
	macOSOnly := &appleLifecycle{Platforms: []platformLifecycle{{Platform: "iOS", Introduced: "n/a"}, {Platform: "macOS", Introduced: "14.0", Removed: "27.0"}}}
	assert.False(t, isAvailableOnEveryPlatformNamed(notIntroduced, nil))
	assert.False(t, isAvailableOnEveryPlatformNamed(nil, nil))
	assert.True(t, isAvailableOnEveryPlatformNamed(macOSOnly, nil))
	assert.True(t, isAvailableOnEveryPlatformNamed(macOSOnly, []string{"macOS"}))
	assert.False(t, isAvailableOnEveryPlatformNamed(macOSOnly, []string{"macOS", "iOS"}))
	// Removal only matters on a platform the request names, or on any the key is on when it names none.
	assert.True(t, isRemovedOnAPlatformThatMatters(macOSOnly, nil))
	assert.False(t, isRemovedOnAPlatformThatMatters(macOSOnly, []string{"iOS"}))
	assert.False(t, isRemovedOnAPlatformThatMatters(nil, nil))
}

// A Generator is shared by concurrent requests, which share the schema and prompt caches.
func TestGenerateAppleConcurrently(t *testing.T) {
	generator := testGenerator(appleConcurrentClient{})
	generator.newUUID = func() string { return "00000000-0000-4000-8000-000000000000" }
	generator.newToken = func() string { return "a1b2c3d4" }
	instructions := []string{"Require a passcode with at least 8 characters", "Turn off AirDrop"}
	results := make([]*Result, 8)
	errs := make([]error, 8)
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() {
			results[i], errs[i] = generator.Generate(t.Context(), PlatformApple, instructions[i%2])
		})
	}
	wg.Wait()
	for i, result := range results {
		require.NoError(t, errs[i])
		require.NotNil(t, result.Profile, result.Reason)
		assert.Equal(t, results[i%2].Profile, result.Profile)
	}
	assert.Equal(t, ProfileTypeDDM, results[0].ProfileType)
	assert.Equal(t, ProfileTypeMobileconfig, results[1].ProfileType)
}

// appleConcurrentClient routes a passcode request to a declaration and anything else to a .mobileconfig shown the whole
// schema, so both whole-schema prompts are built at once.
type appleConcurrentClient struct{}

func (appleConcurrentClient) Prompt(_ context.Context, req llm.Request) (*llm.Response, error) {
	isPasscode := strings.Contains(req.Prompt, "passcode")
	if req.TextAnswer {
		if isPasscode {
			return &llm.Response{Text: routesToADeclaration}, nil
		}
		return &llm.Response{}, nil
	}
	answer := settingsResponse("airdrop.mobileconfig", nil, payload("com.apple.applicationaccess", map[string]any{"allowAirDrop": false}))
	if isPasscode {
		answer = responseWith(`{"Type": "com.apple.configuration.passcode.settings", "Identifier": "com.example.passcode", "Payload": {"MinimumLength": 8}}`)
	}
	b, err := json.Marshal(answer)
	return &llm.Response{JSON: b}, err
}

func (appleConcurrentClient) CheckSettings(context.Context, ...string) (map[string]llm.Category, error) {
	return nil, nil
}
