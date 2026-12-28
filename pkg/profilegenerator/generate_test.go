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

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeClient answers the area lookup with lookupAreas and each generation with the next of generations, which is a
// JSON answer, or an error to return.
type fakeClient struct {
	lookupAreas  []string
	lookupErr    error
	generations  []any
	lookups      []llm.Request
	generateReqs []llm.Request
	// routerReply is the Apple router's answer: text, an error, or routerNeverAnswers.
	routerReply any
	routerReqs  []llm.Request
	// endRequest, when set, is called during the area lookup or the router call, to end the request while it runs.
	endRequest func()
}

// routerNeverAnswers is a router that's still thinking when it's given up on.
var routerNeverAnswers = struct{}{}

func (c *fakeClient) Prompt(ctx context.Context, req llm.Request) (*llm.Response, error) {
	if req.TextAnswer {
		c.routerReqs = append(c.routerReqs, req)
		if c.endRequest != nil {
			c.endRequest()
		}
		switch reply := c.routerReply.(type) {
		case error:
			return nil, reply
		case string:
			return &llm.Response{Text: reply}, nil
		case struct{}:
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return &llm.Response{}, nil
	}
	if strings.Contains(req.CachedSystemPrompt, "Windows CSP node a profile can set") {
		c.lookups = append(c.lookups, req)
		if c.endRequest != nil {
			c.endRequest()
		}
		if c.lookupErr != nil {
			return nil, c.lookupErr
		}
		answer, err := json.Marshal(map[string][]string{"areas": c.lookupAreas})
		return &llm.Response{JSON: answer}, err
	}
	c.generateReqs = append(c.generateReqs, req)
	outcome := c.generations[0]
	c.generations = c.generations[1:]
	if err, ok := outcome.(error); ok {
		return nil, err
	}
	answer, err := json.Marshal(outcome)
	return &llm.Response{JSON: answer}, err
}

func (c *fakeClient) CheckSettings(context.Context, ...string) (map[string]llm.Category, error) {
	return nil, nil
}

func generateWindows(t *testing.T, client *fakeClient, instructions string) *Result {
	t.Helper()
	if client.lookupAreas == nil {
		client.lookupAreas = []string{"Storage"}
	}
	result, err := New(client, FleetdmComModels, slog.New(slog.NewTextHandler(io.Discard, nil))).Generate(t.Context(), PlatformWindows, instructions)
	require.NoError(t, err)
	return result
}

// responseWith is a model answer with a profile the model wrote itself.
func responseWith(profile string, deliveryNotes ...string) map[string]any {
	return map[string]any{"configurationProfile": profile, "profileFilename": "profile", "deliveryNotes": strings.Join(deliveryNotes, ""), "settingsEnforced": []map[string]string{{"name": "setting", "value": "value"}}}
}

func commandsResponse(filename, deliveryNotes string, commands ...map[string]any) map[string]any {
	return map[string]any{"profileFilename": filename, "deliveryNotes": deliveryNotes, "commands": commands}
}

func replace(locURI string, data any) map[string]any {
	return map[string]any{"verb": "Replace", "locURI": locURI, "data": data}
}

func policy(locURI, format string, data any) string {
	return `<Replace><Item><Meta><Format xmlns="syncml:metinf">` + format + `</Format></Meta><Target><LocURI>` + locURI + `</LocURI></Target><Data>` + toText(data) + `</Data></Item></Replace>`
}

func toText(data any) string {
	b, _ := json.Marshal(data)
	if s, ok := data.(string); ok {
		return s
	}
	return string(b)
}

func TestGenerateWindowsPlatform(t *testing.T) {
	client := &fakeClient{generations: []any{commandsResponse("camera.xml", "", replace("./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera", 0))}}
	result := generateWindows(t, client, "Turn off the camera")
	require.NotNil(t, result.Profile, result.Reason)
	assert.Equal(t, ProfileTypeCSP, result.ProfileType)
	assert.Equal(t, []string{"Storage"}, result.WindowsCSPAreasProvided)
	assert.Contains(t, result.Profile.Profile, "<LocURI>./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera</LocURI>")
	assert.Equal(t, "camera.xml", result.Profile.ProfileFilename)
	assert.Equal(t, []EnforcedSetting{{Name: "Camera/AllowCamera", Value: "0"}}, result.Profile.Items)
	assert.Equal(t, []AdditionalProfile{}, result.Profile.AdditionalProfiles)
}

func TestGenerateWindowsFailsUnwritableCommands(t *testing.T) {
	client := &fakeClient{generations: []any{map[string]any{
		"profileFilename": "scan.xml", "deliveryNotes": "",
		"commands":             []map[string]any{{"verb": "Exec", "locURI": "./Device/Vendor/MSFT/Defender/Scan/Quick"}},
		"configurationProfile": "<Exec><Item><Target><LocURI>./Device/Vendor/MSFT/Defender/Scan/Quick</LocURI></Target></Item></Exec>",
		"settingsEnforced":     []map[string]string{{"name": "Scan/Quick", "value": ""}},
	}}}
	result := generateWindows(t, client, "Run a quick scan")
	assert.Nil(t, result.Profile)
	assert.Contains(t, result.Reason, "runs a one-time command")
}

func TestGenerateWindowsChecksTheContentIsAProfile(t *testing.T) {
	result := generateWindows(t, &fakeClient{generations: []any{responseWith("Set Camera/AllowCamera to 0 to turn the camera off.")}}, "Turn off the camera")
	assert.Nil(t, result.Profile)
	assert.True(t, result.ContentDidNotMatchProfileType)

	result = generateWindows(t, &fakeClient{generations: []any{responseWith("<Replace>\n  <Item>\n    <Target>\n      <LocURI>./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera</LocURI>\n    </Target>\n    <Data>0</Data>\n  </Item>\n</Replace>")}}, "Turn off the camera")
	assert.NotNil(t, result.Profile)
}

func TestWindowsReferenceLeavesOutCSPsAProfileMustNotWrite(t *testing.T) {
	client := &fakeClient{lookupAreas: []string{"AppLocker CSP", "DMClient CSP", "Storage"}, generations: []any{map[string]any{"couldNotGenerateProfile": true}}}
	result := generateWindows(t, client, "Block notepad.exe with AppLocker")
	// The keyword search may add areas of its own.
	named := slices.DeleteFunc(slices.Clone(result.WindowsCSPAreasProvided), func(area string) bool { return !slices.Contains(client.lookupAreas, area) })
	assert.Equal(t, []string{"Storage"}, named)
	assert.NotRegexp(t, `/MSFT/(AppLocker|DMClient)/`, client.generateReqs[0].SystemPrompt)
}

func TestGenerateWindowsRefusesCSPsAProfileMustNotWrite(t *testing.T) {
	for name, tc := range map[string]struct {
		answer map[string]any
		reason string
	}{
		"written from commands": {
			commandsResponse("block-notepad.xml", "", replace("./Vendor/MSFT/AppLocker/ApplicationLaunchRestrictions/Notepad/EXE/Policy", `<RuleCollection Type="Exe" EnforcementMode="Enabled"/>`)),
			"^AppLocker rules can't be generated here\\.",
		},
		"written by the model": {
			responseWith(policy("./Vendor/MSFT/DMClient/Provider/MS%20DM%20Server/Poll/IntervalForRemainingScheduledRetries", "int", 5)),
			"^The DMClient CSP can't be written here\\.",
		},
		"whatever whitespace its LocURI tag carries": {
			responseWith(`<Replace><Item><Meta><Format xmlns="syncml:metinf">chr</Format></Meta><Target><LocURI >./Vendor/MSFT/AppLocker/ApplicationLaunchRestrictions/Notepad/EXE/Policy</LocURI></Target><Data>x</Data></Item></Replace>`),
			"^AppLocker rules can't be generated here\\.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			result := generateWindows(t, &fakeClient{generations: []any{tc.answer}}, "Block notepad.exe")
			assert.Nil(t, result.Profile)
			assert.Regexp(t, tc.reason, result.Reason)
		})
	}

	// Not for a LocURI quoted in a value.
	result := generateWindows(t, &fakeClient{generations: []any{commandsResponse("sign-in-message.xml", "", replace("./Device/Vendor/MSFT/Policy/Config/LocalPoliciesSecurityOptions/InteractiveLogon_MessageTextForUsersAttemptingToLogOn", "Ask IT before changing <LocURI>./Vendor/MSFT/AppLocker/ApplicationLaunchRestrictions</LocURI>."))}}, "Show a sign-in message")
	assert.NotNil(t, result.Profile)
}

const storeNote = "Turning off the Microsoft Store works only on Windows Enterprise, Education, and IoT Enterprise. On Windows Pro, the Store stays available, and blocking it there takes an AppLocker rule."

func TestGenerateWindowsNotesNodesThatMayDoNothing(t *testing.T) {
	result := generateWindows(t, &fakeClient{generations: []any{commandsResponse("store.xml", "A note from the model.",
		replace("./Device/Vendor/MSFT/Policy/Config/ApplicationManagement/AllowStore", 0),
		replace("./User/Vendor/MSFT/Policy/Config/WindowsAI/TurnOffWindowsCopilot", 1),
		replace("./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera", 0),
		replace("./Device/Vendor/MSFT/Policy/Config/ApplicationManagement/AllowStore", 0),
	)}}, "Turn off the camera")
	assert.Equal(t, "A note from the model. Microsoft has deprecated ApplicationManagement/AllowStore and WindowsAI/TurnOffWindowsCopilot, so they may have no effect on current versions of Windows.", result.Profile.DeliveryNotes)

	// When the model wrote the profile itself.
	result = generateWindows(t, &fakeClient{generations: []any{responseWith(policy("./User/Vendor/MSFT/Policy/Config/WindowsAI/TurnOffWindowsCopilot", "int", 1) + policy("./Device/Vendor/MSFT/Policy/Config/ADMX_WindowsStore/RemoveWindowsStore_2", "chr", "&lt;enabled/&gt;"))}}, "Turn off the camera")
	assert.Equal(t, "Microsoft has deprecated WindowsAI/TurnOffWindowsCopilot, so it may have no effect on current versions of Windows. "+storeNote, result.Profile.DeliveryNotes)

	// That turning off the Store does nothing on Windows Pro, in either scope.
	for _, locURI := range []string{"./Device/Vendor/MSFT/Policy/Config/ADMX_WindowsStore/RemoveWindowsStore_2", "./User/Vendor/MSFT/Policy/Config/ADMX_WindowsStore/RemoveWindowsStore_1"} {
		result = generateWindows(t, &fakeClient{generations: []any{commandsResponse("store.xml", "", replace(locURI, "<enabled/>"))}}, "Turn off the Store")
		assert.Equal(t, storeNote, result.Profile.DeliveryNotes, locURI)
	}

	// But not for nodes that do what they say.
	result = generateWindows(t, &fakeClient{generations: []any{commandsResponse("store.xml", "",
		replace("./Device/Vendor/MSFT/Policy/Config/ADMX_WindowsStore/RemoveWindowsStore_2", "<disabled/>"),
		replace("./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera", 0),
	)}}, "Turn off the camera")
	assert.Empty(t, result.Profile.DeliveryNotes)
}

func TestGenerateWindowsKeepsLinksOutOfDeclineReasons(t *testing.T) {
	for reason, want := range map[string]string{
		"Edge has no CSP nodes. See https://learn.microsoft.com/en-us/deployedge/ for its ADMX templates.": "Edge has no CSP nodes. See for its ADMX templates.",
		"Use the [Edge ADMX templates](https://learn.microsoft.com/deployedge) instead.":                   "Use the Edge ADMX templates instead.",
		"No such setting (www.example.com).":                                                               "No such setting.",
		"No such setting.":                                                                                 "No such setting.",
	} {
		result := generateWindows(t, &fakeClient{generations: []any{map[string]any{"couldNotGenerateProfile": true, "reasonWhyAProfileCouldNotBeGenerated": reason}}}, "Configure Edge")
		assert.Nil(t, result.Profile)
		assert.Equal(t, want, result.Reason)
		assert.False(t, result.Refused)
	}
}

func chromePolicy(name, data string, recommended bool) string {
	area, suffix := "googlechrome~Startup", ""
	if recommended {
		area, suffix = "googlechrome_recommended~Startup_recommended", "_recommended"
	}
	return policy("./Device/Vendor/MSFT/Policy/Config/GoogleChrome~Policy~"+area+"/"+name+suffix, "chr", "<![CDATA["+data+"]]>")
}

func TestGenerateWindowsNotesWhatAChromeHomepageNeeds(t *testing.T) {
	homepageLocation := chromePolicy("HomepageLocation", `<enabled/><data id="HomepageLocation" value="https://example.com"/>`, false)
	notesFor := func(profile string, deliveryNotes ...string) string {
		result := generateWindows(t, &fakeClient{generations: []any{responseWith(profile, deliveryNotes...)}}, "Set the Google Chrome homepage to https://example.com")
		require.NotNil(t, result.Profile, result.Reason)
		return result.Profile.DeliveryNotes
	}

	// When the profile only sets the homepage URL.
	notes := notesFor(homepageLocation)
	assert.Contains(t, notes, "disable HomepageIsNewTabPage")
	assert.Contains(t, notes, "enable ShowHomeButton")
	assert.Contains(t, notes, "RestoreOnStartupURLs")

	// Naming only what is missing.
	notes = notesFor(homepageLocation + chromePolicy("HomepageIsNewTabPage", "<disabled/>", false))
	assert.NotContains(t, notes, "HomepageIsNewTabPage")
	assert.Contains(t, notes, "enable ShowHomeButton")

	// For the recommended homepage too.
	assert.Contains(t, notesFor(chromePolicy("HomepageLocation", `<enabled/><data id="HomepageLocation" value="https://example.com"/>`, true)), "disable HomepageIsNewTabPage")

	// But not when the profile sets everything.
	notes = notesFor(homepageLocation +
		chromePolicy("HomepageIsNewTabPage", "<disabled/>", false) +
		chromePolicy("ShowHomeButton", "<enabled/>", false) +
		chromePolicy("RestoreOnStartup", `<enabled/><data id="RestoreOnStartup" value="4"/>`, false) +
		chromePolicy("RestoreOnStartupURLs", `<enabled/><data id="RestoreOnStartupURLsDesc" value="1&#xF000;https://example.com"/>`, false))
	assert.NotRegexp(t, `HomepageIsNewTabPage|ShowHomeButton|RestoreOnStartup`, notes)

	// When startup does not open the URLs.
	homeButtonShown := homepageLocation + chromePolicy("HomepageIsNewTabPage", "<disabled/>", false) + chromePolicy("ShowHomeButton", "<enabled/>", false)
	for _, startup := range []string{
		chromePolicy("RestoreOnStartup", `<enabled/><data id="RestoreOnStartup" value="1"/>`, false) + chromePolicy("RestoreOnStartupURLs", `<enabled/><data id="RestoreOnStartupURLsDesc" value="1&#xF000;https://example.com"/>`, false),
		chromePolicy("RestoreOnStartup", `<enabled/><data id="RestoreOnStartup" value="4"/>`, false),
	} {
		notes = notesFor(homeButtonShown + startup)
		assert.Contains(t, notes, "RestoreOnStartupURLs")
		assert.Regexp(t, `\bRestoreOnStartup to 4\b`, notes)
		assert.NotContains(t, notes, "ShowHomeButton")
	}

	// Going by the mandatory policy when its recommended twin differs, in either order.
	mandatoryOn := chromePolicy("HomepageIsNewTabPage", "<enabled/>", false)
	recommendedOff := chromePolicy("HomepageIsNewTabPage", "<disabled/>", true)
	for _, pair := range []string{mandatoryOn + recommendedOff, recommendedOff + mandatoryOn} {
		assert.Contains(t, notesFor(homepageLocation+pair), "disable HomepageIsNewTabPage")
	}

	// Even when the model mentions the New Tab page for something else.
	assert.Contains(t, notesFor(homepageLocation, "Startup opens the New Tab page unless RestoreOnStartup is set."), "disable HomepageIsNewTabPage")

	// But not when the model already explained it.
	notes = notesFor(homepageLocation, "Chrome uses the New Tab page as the homepage unless HomepageIsNewTabPage is disabled.")
	assert.Equal(t, 1, strings.Count(notes, "HomepageIsNewTabPage"))
	assert.Contains(t, notes, "enable ShowHomeButton")
	assert.Contains(t, notes, "RestoreOnStartupURLs")

	// But not when the homepage policy is disabled.
	assert.NotContains(t, notesFor(chromePolicy("HomepageLocation", "<disabled/>", false)), "HomepageIsNewTabPage")
}

func deviceLockPolicy(name string, data int) string {
	return policy("./Device/Vendor/MSFT/Policy/Config/DeviceLock/"+name, "int", data)
}

func TestGenerateWindowsNotesWhichPasswordNodesItUsed(t *testing.T) {
	notesFor := func(instructions, profile string, deliveryNotes ...string) string {
		result := generateWindows(t, &fakeClient{generations: []any{responseWith(profile, deliveryNotes...)}}, instructions)
		require.NotNil(t, result.Profile, result.Reason)
		return result.Profile.DeliveryNotes
	}
	const passwords = "Require passwords to be at least 10 characters long"

	notes := notesFor(passwords, deviceLockPolicy("MinimumPasswordLength", 10)+deviceLockPolicy("PasswordComplexity", 1), "A note from the model.")
	assert.Regexp(t, `^A note from the model\. These are Windows' password policy settings for user accounts`, notes)
	assert.Contains(t, notes, "Windows 11, version 22H2 or 23H2 with KB5053657")
	assert.Contains(t, notes, "ask for the device lock's password settings")

	notes = notesFor(passwords, "<Atomic>"+deviceLockPolicy("DevicePasswordEnabled", 0)+deviceLockPolicy("MinDevicePasswordLength", 10)+"</Atomic>")
	assert.Regexp(t, `^These are the device lock's password settings`, notes)
	assert.Contains(t, notes, "ask for an account password policy")

	// Asked for as a PIN, offering Windows Hello for Business instead of the account policy.
	notes = notesFor("Require a 6 digit pin for unlock", "<Atomic>"+deviceLockPolicy("DevicePasswordEnabled", 0)+deviceLockPolicy("MinDevicePasswordLength", 6)+"</Atomic>")
	assert.Regexp(t, `^These are the device lock's password settings`, notes)
	assert.Contains(t, notes, "Windows Hello for Business PIN policy on devices joined to Microsoft Entra")
	assert.Contains(t, notes, "ask again with your Entra tenant ID")
	assert.NotContains(t, notes, "account password policy")

	// Both, without offering either as an alternative.
	notes = notesFor(passwords, "<Atomic>"+deviceLockPolicy("DevicePasswordEnabled", 0)+deviceLockPolicy("MinDevicePasswordLength", 6)+deviceLockPolicy("PasswordComplexity", 1)+"</Atomic>")
	assert.Regexp(t, `^This profile sets both Windows' password policy for user accounts and the device lock's password settings`, notes)
	assert.Contains(t, notes, "Windows 11, version 22H2 or 23H2 with KB5053657")
	assert.Contains(t, notes, "every local account change its password at next sign-in")
	assert.NotContains(t, notes, "ask for")

	// But not for device lock settings that have no account policy counterpart, nor for a lookalike node name.
	assert.Empty(t, notesFor(passwords, "<Atomic>"+deviceLockPolicy("DevicePasswordEnabled", 0)+deviceLockPolicy("MaxInactivityTimeDeviceLock", 15)+"</Atomic>"))
	assert.Empty(t, notesFor(passwords, deviceLockPolicy("MinimumPasswordLengthAudit", 12)))
}

func TestGenerateWindowsNotesAWindowsHelloTenant(t *testing.T) {
	const tenantID = "AAAAAAAA-BBBB-4CCC-8DDD-EEEEEEEEEEEE"
	pinComplexity := func(name string, data int) string {
		return policy("./Device/Vendor/MSFT/PassportForWork/"+tenantID+"/Policies/PINComplexity/"+name, "int", data)
	}
	result := generateWindows(t, &fakeClient{generations: []any{responseWith(pinComplexity("MinimumPINLength", 6) + pinComplexity("Digits", 1))}}, "Require a Windows Hello PIN of at least 6 digits for Entra tenant "+tenantID)
	assert.Equal(t, "These Windows Hello for Business settings apply only to devices joined to the Microsoft Entra tenant "+strings.ToLower(tenantID)+", so scope this profile to those devices.", result.Profile.DeliveryNotes)

	result = generateWindows(t, &fakeClient{generations: []any{responseWith(policy("./Device/Vendor/MSFT/PassportForWork/Biometrics/FacialFeaturesUseEnhancedAntiSpoofing", "bool", "true"))}}, "Require enhanced anti-spoofing for Windows Hello face recognition.")
	assert.Empty(t, result.Profile.DeliveryNotes)
}

func TestGenerateWindowsNotesARemovableStorageBlockBlocksMoreThanUSB(t *testing.T) {
	notesFor := func(profile string) string {
		result := generateWindows(t, &fakeClient{generations: []any{responseWith(profile)}}, "block usb storage")
		require.NotNil(t, result.Profile, result.Reason)
		return result.Profile.DeliveryNotes
	}
	denyAll := func(data string) string {
		return policy("./Device/Vendor/MSFT/Policy/Config/ADMX_RemovableStorage/RemovableStorageClasses_DenyAll_Access_2", "chr", "<![CDATA["+data+"]]>")
	}

	assert.Regexp(t, `This blocks all removable storage, not only USB drives: CD/DVD drives`, notesFor(denyAll("<enabled/>")))
	// But not when the policy is turned off, nor when only writing is blocked.
	assert.NotContains(t, notesFor(denyAll("<disabled/>")), "removable storage")
	assert.NotContains(t, notesFor(policy("./Device/Vendor/MSFT/Policy/Config/Storage/RemovableDiskDenyWriteAccess", "int", 1)), "removable storage")
}

func TestWindowsPromptAlwaysShowsRemovableStorageForUSB(t *testing.T) {
	// Matched as a node line, since the USB storage rule names the node too.
	nodeLine := `(?m)^ {2}RemovableStorageClasses_DenyAll_Access_2 `
	assert.Regexp(t, nodeLine, windowsSystemPromptFor(t, []string{"Storage"}, "block usb storage"))
	assert.NotRegexp(t, nodeLine, windowsSystemPromptFor(t, []string{"DeviceLock"}, "Require a password"))
}

func TestWindowsPromptShowsTheBluetoothRadioSwitch(t *testing.T) {
	// Matched as a node line, since the Bluetooth rule names the node too.
	nodeLine := `(?m)^ {2}AllowBluetooth int 0=Disallow Bluetooth`
	const rule = "sets Connectivity/AllowBluetooth to 0"

	for name, tc := range map[string]struct {
		areas        []string
		instructions string
	}{
		"the lookup only finds discovery and pairing": {[]string{"Bluetooth"}, "block usb storage and disable bluetooth so nobody can exfiltrate data"},
		"the lookup only finds the other settings":    {[]string{"DeviceLock"}, "lock after 5 minutes and turn off Bluetooth"},
		"the request abbreviates it":                  {[]string{"DeviceLock"}, "firewall:on; bt:off; idle-lock:600s"},
		"the request doesn't name it":                 {[]string{"Bluetooth"}, "stop wireless headsets from connecting"},
		"the lookup finds both":                       {[]string{"Bluetooth", "Connectivity"}, "Turn off Bluetooth"},
		"only the USB storage area was added":         {[]string{}, "block usb storage and disable bluetooth"},
	} {
		t.Run(name, func(t *testing.T) {
			prompt := windowsSystemPromptFor(t, tc.areas, tc.instructions)
			assert.Len(t, regexp.MustCompile(nodeLine).FindAllString(prompt, -1), 1)
			assert.Contains(t, prompt, rule)
		})
	}

	assert.NotRegexp(t, nodeLine, windowsSystemPromptFor(t, []string{"DeviceLock"}, "Require a password"))

	// With no areas found, the model isn't held to a list, and one that only covers Bluetooth would make it decline the
	// request's other settings.
	prompt := windowsSystemPromptFor(t, []string{}, "Disable Bluetooth and turn off the camera")
	assert.Contains(t, prompt, windowsReferenceWithoutNodes)
	assert.NotRegexp(t, nodeLine, prompt)
	assert.Contains(t, prompt, rule)
}

func TestGenerateWindowsNotesAWallpaperLockNeedsAnImage(t *testing.T) {
	userPolicy := func(area, name, data string) string {
		return policy("./User/Vendor/MSFT/Policy/Config/"+area+"/"+name, "chr", "<![CDATA["+data+"]]>")
	}
	wallpaperLock := userPolicy("ADMX_ControlPanelDisplay", "CPL_Personalization_NoDesktopBackgroundUI", "<enabled/>")
	desktopImageURL := func(data string) string {
		return policy("./Vendor/MSFT/Personalization/DesktopImageUrl", "chr", data)
	}
	notesFor := func(profile string, deliveryNotes ...string) string {
		result := generateWindows(t, &fakeClient{generations: []any{responseWith(profile, deliveryNotes...)}}, "Prevent users from changing the desktop wallpaper")
		require.NotNil(t, result.Profile, result.Reason)
		return result.Profile.DeliveryNotes
	}

	notes := notesFor(wallpaperLock, "A note from the model.")
	assert.Regexp(t, `^A note from the model\. Users can still change the wallpaper`, notes)
	assert.Contains(t, notes, "ADMX_Desktop/Wallpaper")
	assert.Contains(t, notes, "DesktopImageUrl")

	// But not when the profile also sets an image, either way.
	for _, image := range []string{userPolicy("ADMX_Desktop", "Wallpaper", `<enabled/><data id="WallpaperName" value="C:\Wallpaper\corp.jpg"/>`), desktopImageURL("https://example.com/wallpaper.jpg")} {
		// The image's own ADMX defaults can still be noted.
		assert.NotContains(t, notesFor(wallpaperLock+image), "Users can still change the wallpaper")
	}
	// Even when the image URL is blank.
	for _, blank := range []string{"", "<![CDATA[ ]]>"} {
		assert.Regexp(t, `^Users can still change the wallpaper`, notesFor(wallpaperLock+desktopImageURL(blank)), blank)
	}
	// Even when the model's own note names one of the image settings.
	assert.Regexp(t, `^DesktopImageUrl is not needed for this profile\. Users can still change the wallpaper`, notesFor(wallpaperLock, "DesktopImageUrl is not needed for this profile."))
	// But not when the lock is disabled.
	assert.Empty(t, notesFor(userPolicy("ADMX_ControlPanelDisplay", "CPL_Personalization_NoDesktopBackgroundUI", "<disabled/>")))
}

// The retry itself is the llm package's: these check what the pipeline asks of it.
func TestGenerateWindowsRetries(t *testing.T) {
	startedAt := time.Now()
	client := &fakeClient{generations: []any{responseWith(policy("./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera", "int", 0))}}
	generateWindows(t, client, "Turn off the camera")
	require.Len(t, client.generateReqs, 1)
	// A retry that starts after about 4 seconds, with a generation taking up to 5, would finish after Fleet has
	// stopped waiting.
	assert.WithinDuration(t, startedAt.Add(5*time.Second), client.generateReqs[0].RetryBefore, time.Second)
	// The lookup isn't retried: without it, the profile is still generated.
	assert.True(t, client.lookups[0].RetryBefore.IsZero())

	// But not after a refusal, which is a decline.
	client = &fakeClient{generations: []any{&llm.Error{Category: llm.CategoryRefused, ModelAnswered: true}}}
	result := generateWindows(t, client, "Turn off the camera")
	assert.Nil(t, result.Profile)
	assert.Empty(t, result.Reason)
	assert.True(t, result.Refused)
	assert.Len(t, client.generateReqs, 1)
}

func TestGenerateWindowsFailures(t *testing.T) {
	// A failed lookup still generates, from the keyword search's areas: none for this request.
	client := &fakeClient{lookupErr: &llm.Error{Category: llm.CategoryUnreachable}, generations: []any{commandsResponse("camera.xml", "", replace("./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera", 0))}}
	result := generateWindows(t, client, "Turn off the camera")
	assert.NotNil(t, result.Profile)
	assert.Empty(t, result.WindowsCSPAreasProvided)
	assert.Contains(t, client.generateReqs[0].SystemPrompt, windowsReferenceWithoutNodes)

	// A lookup that fails because the request is over doesn't go on to generate.
	ctx, cancel := context.WithCancel(t.Context())
	client = &fakeClient{lookupErr: &llm.Error{Category: llm.CategoryUnreachable}, endRequest: cancel}
	_, err := New(client, FleetdmComModels, slog.New(slog.NewTextHandler(io.Discard, nil))).Generate(ctx, PlatformWindows, "Turn off the camera")
	require.Error(t, err)
	assert.Empty(t, client.generateReqs)

	// A failed generation is an error that says whether the model answered.
	client = &fakeClient{lookupAreas: []string{"Camera"}, generations: []any{&llm.Error{Category: llm.CategoryNoCredits, StatusCode: 400}}}
	_, err = New(client, FleetdmComModels, slog.New(slog.NewTextHandler(io.Discard, nil))).Generate(t.Context(), PlatformWindows, "Turn off the camera")
	llmErr, ok := errors.AsType[*llm.Error](err)
	require.True(t, ok, err)
	assert.Equal(t, llm.CategoryNoCredits, llmErr.Category)

	generator := New(&fakeClient{}, FleetdmComModels, slog.New(slog.NewTextHandler(io.Discard, nil)))
	_, err = generator.Generate(t.Context(), PlatformWindows, "")
	require.Error(t, err)
	_, err = generator.Generate(t.Context(), "linux", "Turn off the camera")
	require.Error(t, err)
}

// Every system prompt the generator caches must be byte-for-byte the same on every request: a prompt that differs by
// one character is a cache miss that still pays for the cache write.
func TestWindowsCachedPromptPrefixes(t *testing.T) {
	instructions := []string{
		"Turn off AirDrop",
		"Require a passcode with at least 8 characters",
		"Block write access to removable storage",
		"Set the Google Chrome homepage to https://intranet.example.com",
		"Set Google Chrome's default search engine, but let users change it",
		"Turn off the camera",
	}
	var lookupPrompts []string
	for _, instruction := range instructions {
		client := &fakeClient{generations: []any{map[string]any{"couldNotGenerateProfile": true}}}
		generateWindows(t, client, instruction)
		lookupPrompts = append(lookupPrompts, client.lookups[0].CachedSystemPrompt)
		// The generation's system prompt carries the nodes picked for this one request, so caching it would only pay
		// for writes.
		assert.Empty(t, client.generateReqs[0].CachedSystemPrompt)
		assert.Equal(t, "claude-haiku-5-5", client.lookups[0].Model)
	}
	require.Len(t, slices.Compact(slices.Clone(lookupPrompts)), 1, "the Windows lookup's cached system prompt differs between requests")
	for _, prompt := range lookupPrompts {
		assert.NotContains(t, prompt, "GoogleChrome~Policy", "third-party groups depend on the request, so they are not cached")
	}
}

// A Fleet server shares one generator between requests, and the first ones load the reference together.
func TestGenerateWindowsConcurrently(t *testing.T) {
	generator := New(concurrentClient{}, FleetdmComModels, slog.New(slog.NewTextHandler(io.Discard, nil)))
	results := make([]*Result, 8)
	errs := make([]error, 8)
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() {
			results[i], errs[i] = generator.Generate(t.Context(), PlatformWindows, "Set the Google Chrome homepage and turn off the camera")
		})
	}
	wg.Wait()
	for i, result := range results {
		require.NoError(t, errs[i])
		assert.NotNil(t, result.Profile)
		assert.Equal(t, results[0].Profile, result.Profile)
	}
}

// concurrentClient answers every request the same way, so goroutines can share it.
type concurrentClient struct{}

func (concurrentClient) Prompt(_ context.Context, req llm.Request) (*llm.Response, error) {
	if strings.Contains(req.CachedSystemPrompt, "Windows CSP node a profile can set") {
		return &llm.Response{JSON: json.RawMessage(`{"areas": ["Camera", "GoogleChrome~Policy~googlechrome~Startup"]}`)}, nil
	}
	answer, err := json.Marshal(commandsResponse("camera.xml", "", replace("./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera", 0),
		replace("./Device/Vendor/MSFT/Policy/Config/GoogleChrome~Policy~googlechrome~Startup/HomepageLocation", `<enabled/><data id="HomepageLocation" value="https://example.com"/>`)))
	return &llm.Response{JSON: answer}, err
}

func (concurrentClient) CheckSettings(context.Context, ...string) (map[string]llm.Category, error) {
	return nil, nil
}

// systemPromptFor is the system prompt a Windows generation is sent when the area lookup names these areas.
func windowsSystemPromptFor(t *testing.T, areas []string, instructions string) string {
	t.Helper()
	client := &fakeClient{lookupAreas: areas, generations: []any{map[string]any{"couldNotGenerateProfile": true}}}
	generateWindows(t, client, instructions)
	require.Len(t, client.generateReqs, 1)
	return client.generateReqs[0].SystemPrompt
}

func TestWindowsPromptGivesTheAccountLockoutFormat(t *testing.T) {
	prompt := windowsSystemPromptFor(t, []string{"DeviceLock"}, "Lock the account after 5 failed sign-in attempts")
	assert.Contains(t, prompt, "AccountLockoutPolicy's value is exactly AccountLockoutDuration:<minutes>, AccountLockoutThreshold:<attempts>, ResetAccountLockoutCounterAfter:<minutes>")
	assert.Contains(t, prompt, "Never use MaxDevicePasswordFailedAttempts for it")
	assert.Regexp(t, `a duration other than 0 to be at least the reset time[^\n]* the reset time is never 0`, prompt)
	assert.Contains(t, prompt, "Never change a number the request gives, even when the request's own duration is shorter than its reset time")
}

func TestWindowsPromptSaysWhatARangeValueDoes(t *testing.T) {
	prompt := windowsSystemPromptFor(t, []string{"DeviceLock"}, "lock screen after 0 minutes of inactivity")
	assert.Regexp(t, `(?m)^ {2}MaxInactivityTimeDeviceLock int .*range=\[0-999\] d=0 0=no timeout, never locks`, prompt)
}

func TestWindowsPromptShowsADMXFragments(t *testing.T) {
	prompt := windowsSystemPromptFor(t, []string{"ADMX_ControlPanelDisplay", "MSSLegacy"}, "screen saver timeout 10 minutes")
	assert.Regexp(t, `(?m)^ {2}CPL_Personalization_ScreenSaverTimeOut chr @User <enabled/><data id="ScreenSaverTimeOutFreqSpin" value="\{number 0-599940: Seconds:\}"/> -- `, prompt)
	assert.Regexp(t, `(?m)^ {2}CPL_Personalization_NoDesktopBackgroundUI chr @User <enabled/> -- `, prompt)
	assert.Regexp(t, `(?m)^ {2}IPSourceRoutingProtectionLevel chr admx -- `, prompt)
	assert.Contains(t, prompt, "Encode each value by the kind its placeholder names")

	// Lists named by their own values.
	prompt = windowsSystemPromptFor(t, []string{"ADMX_ErrorReporting", "DeviceInstallation"}, "Exclude notepad.exe from error reporting")
	assert.Contains(t, prompt, `<data id="WerExlusionList" value="{list of value,value: List of applications to be excluded}"/>`)
	assert.Contains(t, prompt, `<data id="DeviceInstall_Classes_Deny_List" value="{list: `)
	assert.Contains(t, prompt, "for a list of value,value, name each entry by its own value")

	// A text element's max length.
	prompt = windowsSystemPromptFor(t, []string{"BitLocker CSP"}, "Show a help desk number on the BitLocker recovery screen")
	assert.Contains(t, prompt, `<data id="RecoveryMessage_Input" value="{text max 900: Custom recovery message option:}"/><data id="RecoveryUrl_Input" value="{text max 500: Custom recovery URL option:}"/>`)

	// A time server needs the NTP sync type, whose default ignores it.
	assert.Contains(t, windowsSystemPromptFor(t, []string{"ADMX_W32Time"}, "Set the NTP time server to pool.ntp.org"), "A request that names a time server sets W32TIME_Type to NTP")

	// The elements with no default to be filled in with.
	prompt = windowsSystemPromptFor(t, []string{"MozillaFirefox~Policy~firefox~Homepage"}, "Set the Firefox homepage to https://example.com")
	assert.Regexp(t, `<data id="HomepageURL" value="\{text: URL:\}"/>\*<data id="HomepageLocked" value="\{boolean: Don't allow the homepage to be changed\.\}"/> -- `, prompt)
	assert.Contains(t, prompt, "drop the rest, which are set to their Group Policy defaults")
}

func TestGenerateWindowsNotesADMXDataIDs(t *testing.T) {
	const screenSaverTimeOut = "./User/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/CPL_Personalization_ScreenSaverTimeOut"
	const setScreenSaver = "./User/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/CPL_Personalization_SetScreenSaver"
	notesFor := func(answer map[string]any) string {
		result := generateWindows(t, &fakeClient{generations: []any{answer}}, "Turn off the camera")
		require.NotNil(t, result.Profile, result.Reason)
		return result.Profile.DeliveryNotes
	}

	// An id Windows' ADMX template for the policy doesn't define.
	assert.Equal(t, "Check the <data> id ADMX_ControlPanelDisplay/CPL_Personalization_ScreenSaverTimeOut: ScreenSaverTimeOutPrompt: not in Windows' ADMX templates, so the device will reject its policy.", notesFor(commandsResponse("screen-saver.xml", "",
		replace(screenSaverTimeOut, `<enabled/><data id="ScreenSaverTimeOutPrompt" value="600"/>`),
		replace(setScreenSaver, `<enabled/><data id="ScreenSaverFilename" value="scrnsave.scr"/>`),
	)))
	// Escaped rather than wrapped in CDATA.
	assert.Equal(t, "Check the <data> id ADMX_ControlPanelDisplay/CPL_Personalization_ScreenSaverTimeOut: ScreenSaverTimeOutPolicy_Value: not in Windows' ADMX templates, so the device will reject its policy.",
		notesFor(responseWith(policy(screenSaverTimeOut, "chr", "&lt;enabled/&gt;&lt;data id=&quot;ScreenSaverTimeOutPolicy_Value&quot; value=&quot;600&quot;/&gt;"))))
	// Whatever its attributes' order, quotes, or spacing.
	assert.Equal(t, "Check the <data> ids ADMX_ControlPanelDisplay/CPL_Personalization_ScreenSaverTimeOut: ScreenSaverTimeOutPrompt, ADMX_ControlPanelDisplay/CPL_Personalization_SetScreenSaver: ScreenSaverFilename_Name: not in Windows' ADMX templates, so the device will reject their policies.", notesFor(commandsResponse("screen-saver.xml", "",
		replace(screenSaverTimeOut, `<enabled/><data value="600" id='ScreenSaverTimeOutPrompt'/>`),
		replace(setScreenSaver, `<enabled/><data id = "ScreenSaverFilename_Name" value="scrnsave.scr"/>`),
	)))
	// On an ADMX-backed policy Windows' templates leave out.
	assert.Equal(t, "Check the <data> id MSSLegacy/IPSourceRoutingProtectionLevel: DisableIPSourceRoutingProtection: its policy isn't in Windows' ADMX templates, so it couldn't be checked.", notesFor(commandsResponse("source-routing.xml", "",
		replace("./Device/Vendor/MSFT/Policy/Config/MSSLegacy/IPSourceRoutingProtectionLevel", `<enabled/><data id="DisableIPSourceRoutingProtection" value="2"/>`),
	)))
	// But not for nodes that do what they say.
	assert.Empty(t, notesFor(commandsResponse("store.xml", "",
		replace("./Device/Vendor/MSFT/Policy/Config/ADMX_WindowsStore/RemoveWindowsStore_2", "<disabled/>"),
		replace("./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera", 0),
		replace("./Device/Vendor/MSFT/Policy/Config/MSSLegacy/IPSourceRoutingProtectionLevel", "<disabled/>"),
	)))
}

func TestGenerateWindowsFillsInADMXDefaults(t *testing.T) {
	const firefoxHomepageURL = "./Device/Vendor/MSFT/Policy/Config/MozillaFirefox~Policy~firefox~Homepage/HomepageURL"
	const ntpClient = "./Device/Vendor/MSFT/Policy/Config/ADMX_W32Time/W32TIME_POLICY_CONFIGURE_NTPCLIENT"
	generate := func(answer map[string]any, instructions string) *GeneratedProfile {
		result := generateWindows(t, &fakeClient{generations: []any{answer}}, instructions)
		require.NotNil(t, result.Profile, result.Reason)
		return result.Profile
	}

	// With the default of a template's policy, naming no default that changes nothing.
	profile := generate(responseWith(policy(firefoxHomepageURL, "chr", `<![CDATA[<enabled/><data id="HomepageURL" value="https://example.com"/>]]>`)), "Set the Firefox homepage to https://example.com")
	assert.Contains(t, profile.Profile, `<![CDATA[<enabled/><data id="HomepageURL" value="https://example.com"/><data id="HomepageLocked" value="false"/>]]>`)
	assert.NotContains(t, profile.DeliveryNotes, "Group Policy default")

	// Naming each default that sets something.
	profile = generate(commandsResponse("ntp.xml", "", replace(ntpClient, `<enabled/><data id="W32TIME_NtpServer" value="time.windows.com,0x9"/>`)), "Turn off the camera")
	assert.Contains(t, profile.Profile, `<data id="W32TIME_NtpServer" value="time.windows.com,0x9"/><data id="W32TIME_Type" value="NT5DS"/><data id="W32TIME_CrossSiteSyncFlags" value="2"/>`)
	assert.Equal(t, "Windows rejects an ADMX policy that leaves out any of its values, so the ones not asked for are set to their Group Policy defaults: W32TIME_Type = NT5DS, W32TIME_CrossSiteSyncFlags = 2, W32TIME_ResolvePeerBackoffMinutes = 15, W32TIME_ResolvePeerBackoffMaxTimes = 7, W32TIME_SpecialPollInterval = 1024, W32TIME_NtpClientEventLogFlags = 0.", profile.DeliveryNotes)

	// Escaping what it adds to a fragment the model escaped rather than wrapped in CDATA.
	profile = generate(responseWith(policy(firefoxHomepageURL, "chr", "&lt;enabled/&gt;&lt;data id=&quot;HomepageURL&quot; value=&quot;https://example.com&quot;/&gt;")), "Set the Firefox homepage to https://example.com")
	assert.Contains(t, profile.Profile, `value=&quot;https://example.com&quot;/&gt;&lt;data id="HomepageLocked" value="false"/&gt;</Data>`)

	// Naming an element with no default for the admin to add.
	profile = generate(commandsResponse("lock-screen.xml", "", replace("./Device/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/CPL_Personalization_ForceDefaultLockScreen", `<enabled/><data id="LockScreenOverlaysDisabled" value="true"/>`)), "Turn off the camera")
	assert.NotContains(t, profile.Profile, "LockScreenImage")
	assert.Equal(t, "Add the <data> element ADMX_ControlPanelDisplay/CPL_Personalization_ForceDefaultLockScreen: LockScreenImage: it has no default, and the device rejects an ADMX policy that leaves one out.", profile.DeliveryNotes)

	// But not to a policy that is complete, disabled, or names an id it doesn't define.
	complete := policy(firefoxHomepageURL, "chr", `<![CDATA[<enabled/><data id="HomepageURL" value="https://example.com"/><data id="HomepageLocked" value="true"/>]]>`)
	disabled := policy(ntpClient, "chr", "<![CDATA[<disabled/>]]>")
	misnamed := policy("./User/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/CPL_Personalization_ScreenSaverTimeOut", "chr", `<![CDATA[<enabled/><data id="ScreenSaverTimeOutPrompt" value="600"/>]]>`)
	profile = generate(responseWith(complete+disabled+misnamed), "Set the Firefox homepage to https://example.com")
	assert.Contains(t, profile.Profile, `value="true"/>]]>`)
	assert.Contains(t, profile.Profile, "<![CDATA[<disabled/>]]>")
	assert.Contains(t, profile.Profile, `value="600"/>]]>`)
	assert.NotRegexp(t, `Group Policy default|Add the <data>`, profile.DeliveryNotes)
}

func TestGenerateWindowsNotesWhatFailedSignInAttemptsDo(t *testing.T) {
	accountLockout := func(data string) string {
		return policy("./Device/Vendor/MSFT/Policy/Config/DeviceLock/AccountLockoutPolicy", "chr", data)
	}
	notesFor := func(profile string, deliveryNotes ...string) string {
		result := generateWindows(t, &fakeClient{generations: []any{responseWith(profile, deliveryNotes...)}}, "Lock the account after 5 failed sign-in attempts")
		require.NotNil(t, result.Profile, result.Reason)
		return result.Profile.DeliveryNotes
	}

	notes := notesFor(accountLockout("AccountLockoutDuration:15, AccountLockoutThreshold:5, ResetAccountLockoutCounterAfter:15"), "A note from the model.")
	assert.Regexp(t, `^A note from the model\. Accounts lock for 15 minutes after 5 failed sign-in attempts, and the count of failed attempts goes back to 0 after 15 minutes without one\.`, notes)
	assert.Contains(t, notes, "Account lockout settings apply only on Windows 11, version 22H2 or 23H2 with KB5053657")
	assert.Regexp(t, `Removing this profile doesn't turn account lockout off(?s:.*) set AccountLockoutThreshold to 0 in this profile instead\.$`, notes)

	assert.Regexp(t, `^Accounts lock until an administrator unlocks them after 3 failed sign-in attempts`, notesFor(accountLockout("AccountLockoutDuration:0, AccountLockoutThreshold:3, ResetAccountLockoutCounterAfter:30")))

	notes = notesFor(accountLockout("AccountLockoutDuration:15, AccountLockoutThreshold:0, ResetAccountLockoutCounterAfter:15"))
	assert.Regexp(t, `^Account lockout is off`, notes)
	assert.NotContains(t, notes, "Removing this profile")

	// Alongside the note on the account password policy, without repeating the Windows versions.
	notes = notesFor(policy("./Device/Vendor/MSFT/Policy/Config/DeviceLock/MinimumPasswordLength", "int", 14) + accountLockout("AccountLockoutDuration:15, AccountLockoutThreshold:5, ResetAccountLockoutCounterAfter:15"))
	assert.Regexp(t, `^These are Windows' password policy settings for user accounts(?s:.*) Accounts lock for 15 minutes after 5 failed sign-in attempts(?s:.*) Account lockout has the same Windows requirement\.`, notes)
	assert.Equal(t, 1, strings.Count(notes, "KB5053657"))

	// A value outside the format or limits Windows takes.
	for _, data := range []string{
		"<AccountLockoutThreshold>5</AccountLockoutThreshold>",
		"BadLogonAttempts=10",
		"AccountLockoutThreshold:5",
		"AccountLockoutDuration:15, AccountLockoutThreshold:1000, ResetAccountLockoutCounterAfter:15",
		"AccountLockoutDuration:15, AccountLockoutThreshold:5, ResetAccountLockoutCounterAfter:0",
	} {
		notes = notesFor(accountLockout(data))
		assert.Regexp(t, `^Check the value of AccountLockoutPolicy: Windows takes AccountLockoutDuration:<minutes>, AccountLockoutThreshold:<attempts>, ResetAccountLockoutCounterAfter:<minutes>(?s:.*) a duration of either 0, which keeps accounts locked until an administrator unlocks them, or 1 to 99999 minutes and at least the reset time\.$`, notes, data)
		assert.NotContains(t, notes, "Accounts lock", data)
	}

	// The two ways to fix a duration shorter than the reset time, even with lockout off.
	for _, data := range []string{"AccountLockoutDuration:5, AccountLockoutThreshold:5, ResetAccountLockoutCounterAfter:30", "AccountLockoutDuration:5, AccountLockoutThreshold:0, ResetAccountLockoutCounterAfter:30"} {
		assert.Equal(t, "Change AccountLockoutPolicy before deploying it: Windows rejects a lockout duration (5 minutes) shorter than the reset time (30 minutes), so raise AccountLockoutDuration to at least 30 or lower ResetAccountLockoutCounterAfter to at most 5.", notesFor(accountLockout(data)), data)
	}

	// The BitLocker recovery a failed-attempt limit forces on a PC, ahead of the model's own note.
	deviceLock := func(name string, data int) string {
		return policy("./Device/Vendor/MSFT/Policy/Config/DeviceLock/"+name, "int", data)
	}
	assert.Regexp(t, `^After 10 failed attempts to unlock it, a Windows PC restarts into BitLocker recovery(?s:.*) ask for an account lockout policy\. A note from the model\.$`,
		notesFor("<Atomic>"+deviceLock("DevicePasswordEnabled", 0)+deviceLock("MaxDevicePasswordFailedAttempts", 10)+"</Atomic>", "A note from the model."))
	// But not when the failed-attempt limit is off.
	assert.Empty(t, notesFor("<Atomic>"+deviceLock("DevicePasswordEnabled", 0)+deviceLock("MaxDevicePasswordFailedAttempts", 0)+"</Atomic>"))
}
