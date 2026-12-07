package profilegenerator

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Ported from fleetdm.com's profile-builders.test.js.

func buildCommands(t *testing.T, commands string, atomic bool) windowsProfile {
	t.Helper()
	reference, err := loadWindowsReference()
	require.NoError(t, err)
	return buildWindowsProfileFromCommands(reference, mustParseJSON(commands).Items, atomic)
}

// A Windows profile is a sequence of commands, so it is checked inside one element.
func wellFormedCommands(profile string) string {
	return whyNotWellFormed("<profile>" + profile + "</profile>")
}

func submatches(pattern, text string) []string {
	var found []string
	for _, match := range regexp.MustCompile(pattern).FindAllStringSubmatch(text, -1) {
		found = append(found, match[1])
	}
	return found
}

func TestWindowsProfileTakesFormatsFromTheReference(t *testing.T) {
	built := buildCommands(t, `[
		{"verb": "replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera", "data": 0, "format": "bool"},
		{"verb": "Replace", "locURI": "./Vendor/MSFT/Firewall/MdmStore/PublicProfile/AllowLocalIpsecPolicyMerge", "data": 0},
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/WiFi/Profile/Corp%20Net/Proxy", "data": "proxy.example.com:8080"},
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/GoogleChrome~Policy~googlechrome~Startup/HomepageLocation", "data": "<enabled/><data id=\"HomepageLocation\" value=\"https://example.com\"/>"}
	]`, false)
	assert.Empty(t, built.UnusableCommands)
	assert.Empty(t, wellFormedCommands(built.Profile))
	profile := withoutWhitespace(built.Profile)
	assert.True(t, appearsInOrder(profile, "<Replace>", "int</Format>", "Camera/AllowCamera</LocURI>", "<Data>0</Data>"))
	assert.True(t, appearsInOrder(profile, "bool</Format>", "AllowLocalIpsecPolicyMerge</LocURI>", "<Data>false</Data>"))
	assert.True(t, appearsInOrder(profile, "chr</Format>", "Corp%20Net/Proxy</LocURI>", "<Data>proxy.example.com:8080</Data>"))
	assert.Contains(t, profile, `<Data><![CDATA[<enabled/><dataid="HomepageLocation"value="https://example.com"/>]]></Data>`)
	assert.NotContains(t, profile, "<Atomic>")
}

func TestWindowsProfileWritesUserOnlyPolicyNodesUnderUser(t *testing.T) {
	built := buildCommands(t, `[
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/ADMX_ControlPanel/NoControlPanel", "data": "<enabled/>"},
		{"verb": "Replace", "locURI": "./Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/CPL_Personalization_NoDesktopBackgroundUI", "data": "<enabled/>"},
		{"verb": "Replace", "locURI": "./User/Vendor/MSFT/Policy/Config/Camera/AllowCamera", "data": 0},
		{"verb": "Replace", "locURI": "./User/Vendor/MSFT/Policy/Config/Autoplay/TurnOffAutoPlay", "data": "<enabled/>"},
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/Autoplay/DisallowAutoplayForNonVolumeDevices", "data": "<enabled/>"}
	]`, false)
	assert.Empty(t, built.UnusableCommands)
	assert.Equal(t, []string{
		"./User/Vendor/MSFT/Policy/Config/ADMX_ControlPanel/NoControlPanel",
		"./User/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/CPL_Personalization_NoDesktopBackgroundUI",
		"./User/Vendor/MSFT/Policy/Config/Camera/AllowCamera",
		"./User/Vendor/MSFT/Policy/Config/Autoplay/TurnOffAutoPlay",
		"./Device/Vendor/MSFT/Policy/Config/Autoplay/DisallowAutoplayForNonVolumeDevices",
	}, submatches(`<LocURI>([^<]*)</LocURI>`, built.Profile))
}

func TestWindowsProfileTakesTheModelsFormatOnlyForUnlistedNodes(t *testing.T) {
	built := buildCommands(t, `[
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Example/Unlisted/Count", "data": 5, "format": "integer"},
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Example/Unlisted/Enabled", "data": true, "format": "Bool"},
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Example/Unlisted/Name", "data": "x", "format": "string"}
	]`, false)
	assert.Empty(t, built.UnusableCommands)
	assert.Equal(t, []string{"int", "bool", "chr"}, submatches(`<Format xmlns="syncml:metinf">([^<]*)</Format>`, built.Profile))
	for _, format := range []string{``, `, "format": "number"`, `, "format": ""`} {
		unlisted := buildCommands(t, `[{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Example/Unlisted/Count", "data": 5`+format+`}]`, false)
		assert.Equal(t, []string{"./Device/Vendor/MSFT/Example/Unlisted/Count is not in the CSP reference and came with no recognized format, so its <Format> is unknown."}, unlisted.UnusableCommands, format)
	}
}

func TestWindowsProfileRejectsExecExceptSCEPEnroll(t *testing.T) {
	built := buildCommands(t, `[{"verb": "Exec", "locURI": "./Device/Vendor/MSFT/Defender/Scan/Quick"}]`, false)
	assert.Equal(t, []string{"./Device/Vendor/MSFT/Defender/Scan/Quick runs a one-time command, which a profile cannot do."}, built.UnusableCommands)
	enroll := buildCommands(t, `[{"verb": "Exec", "locURI": "./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/Corp/Install/Enroll"}]`, false)
	assert.Empty(t, enroll.UnusableCommands)
	assert.True(t, strings.HasPrefix(enroll.Profile, "<Exec>"))
}

func TestWindowsProfileFindsNoNodeForObjectMemberNames(t *testing.T) {
	for _, locURI := range []string{"constructor", "__proto__", "./Device/Vendor/hasOwnProperty"} {
		built := buildCommands(t, `[{"verb": "Replace", "locURI": "`+locURI+`", "data": 1}]`, false)
		assert.Equal(t, []string{locURI + " is not in the CSP reference and came with no recognized format, so its <Format> is unknown."}, built.UnusableCommands, locURI)
	}
}

func TestWindowsProfileRejectsDataThatDoesNotFit(t *testing.T) {
	built := buildCommands(t, `[
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera", "data": true},
		{"verb": "Replace", "locURI": "./Vendor/MSFT/Firewall/MdmStore/PublicProfile/AllowLocalIpsecPolicyMerge", "data": "maybe"},
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/WiFi/Profile/Corp/Proxy"},
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/WiFi/Profile/Corp/Proxy", "data": {"host": "proxy"}},
		{"verb": "Delete", "locURI": "./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera"}
	]`, false)
	require.Len(t, built.UnusableCommands, 5, strings.Join(built.UnusableCommands, "\n"))
	assert.Contains(t, built.UnusableCommands[0], "takes a whole number, not true")
	assert.Contains(t, built.UnusableCommands[1], `takes true or false, not "maybe"`)
	assert.Contains(t, built.UnusableCommands[2], "needs a value")
	assert.Contains(t, built.UnusableCommands[3], "not an object")
	assert.Contains(t, built.UnusableCommands[4], `"Delete" is not a command a profile can carry`)
}

func TestWindowsProfileCreatesInteriorNodesAndWrapsAtomicOnes(t *testing.T) {
	built := buildCommands(t, `[
		{"verb": "Add", "locURI": "./Device/Vendor/MSFT/VPNv2/CorpVPN"},
		{"verb": "Add", "locURI": "./Device/Vendor/MSFT/VPNv2/CorpVPN/ProfileXML", "data": "<VPNProfile><NativeProfile><Servers>vpn.example.com</Servers><RoutingPolicyType>SplitTunnel</RoutingPolicyType></NativeProfile></VPNProfile>"}
	]`, false)
	assert.Empty(t, built.UnusableCommands)
	assert.Empty(t, wellFormedCommands(built.Profile))
	profile := withoutWhitespace(built.Profile)
	assert.True(t, strings.HasPrefix(profile, "<Atomic>") && strings.HasSuffix(profile, "</Atomic>"))
	assert.True(t, appearsInOrder(profile, `<Formatxmlns="syncml:metinf">node</Format>`, "VPNv2/CorpVPN</LocURI>", "</Item>"))
	assert.NotContains(t, profile, "VPNv2/CorpVPN</LocURI></Target><Data>")
	assert.Contains(t, profile, "<Data><![CDATA[<VPNProfile><NativeProfile><Servers>vpn.example.com</Servers>")
	assert.Len(t, buildCommands(t, `[{"verb": "Add", "locURI": "./Device/Vendor/MSFT/VPNv2/CorpVPN", "data": "x"}]`, false).UnusableCommands, 1)
}

func TestWindowsProfileWritesDeviceLockResetsFirst(t *testing.T) {
	built := buildCommands(t, `[
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera", "data": 0},
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/DeviceLock/MinDevicePasswordLength", "data": 6},
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/DeviceLock/AlphanumericDevicePasswordRequired", "data": 1},
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/DeviceLock/MinDevicePasswordComplexCharacters", "data": 1},
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/DeviceLock/DevicePasswordEnabled", "data": 0},
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/DeviceLock/MaxInactivityTimeDeviceLock", "data": 15}
	]`, false)
	assert.Empty(t, built.UnusableCommands)
	assert.Equal(t, []string{"DevicePasswordEnabled", "AlphanumericDevicePasswordRequired", "AllowCamera", "MinDevicePasswordLength", "MinDevicePasswordComplexCharacters", "MaxInactivityTimeDeviceLock"},
		submatches(`/([^/<]+)</LocURI>`, built.Profile))
}

func TestWindowsProfileWrapsEverythingInAtomicWhenAsked(t *testing.T) {
	built := buildCommands(t, `[
		{"locURI": "./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera", "data": 0},
		{"locURI": "./Device/Vendor/MSFT/Policy/Config/Experience/AllowCortana", "data": 0}
	]`, true)
	profile := withoutWhitespace(built.Profile)
	assert.Equal(t, 1, strings.Count(profile, "<Atomic>"))
	assert.Regexp(t, `^<Atomic><Replace>.*</Replace></Atomic>$`, profile)
	// Every line inside the <Atomic> is indented, not only the first of each command.
	assert.Equal(t, "<Atomic>\n  <Replace>\n    <Item>\n", built.Profile[:len("<Atomic>\n  <Replace>\n    <Item>\n")])
}

func TestWindowsProfileKeepsValuesWellFormed(t *testing.T) {
	built := buildCommands(t, `[
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/LocalPoliciesSecurityOptions/InteractiveLogon_MessageTextForUsersAttemptingToLogOn", "data": "Use ends here ]]> really"},
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/LocalPoliciesSecurityOptions/InteractiveLogon_MessageTitleForUsersAttemptingToLogOn", "data": "A & B ]]> C"},
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/DeviceLock/PreventEnablingLockScreenCamera", "data": "<![CDATA[<enabled/>]]>"}
	]`, false)
	assert.Empty(t, built.UnusableCommands)
	assert.Empty(t, wellFormedCommands(built.Profile))
	assert.Contains(t, built.Profile, "<Data>Use ends here ]]&gt; really</Data>")
	assert.Contains(t, built.Profile, "<Data><![CDATA[A & B ]]]]><![CDATA[> C]]></Data>")
	assert.Contains(t, built.Profile, "<Data><![CDATA[<enabled/>]]></Data>")
}

func TestWindowsProfileWritesUserRightsEscapedRatherThanInCDATA(t *testing.T) {
	built := buildCommands(t, `[
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/UserRights/AllowLocalLogOn", "data": "*S-1-5-32-544&#xF000;R&D"},
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/UserRights/DenyLocalLogOn", "data": "<![CDATA[R&D]]>"},
		{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/UserRights/BackupFilesAndDirectories", "data": "*S-1-5-32-544&#xF000;*S-1-5-32-551"}
	]`, false)
	assert.Empty(t, built.UnusableCommands)
	assert.Empty(t, wellFormedCommands(built.Profile))
	assert.NotContains(t, built.Profile, "CDATA")
	assert.Contains(t, built.Profile, "<Data>*S-1-5-32-544&#xF000;R&amp;D</Data>")
	assert.Contains(t, built.Profile, "<Data>R&amp;D</Data>")
	assert.Contains(t, built.Profile, "<Data>*S-1-5-32-544&#xF000;*S-1-5-32-551</Data>")
}

func TestWindowsProfileAddsWiFiNetworks(t *testing.T) {
	built := buildCommands(t, `[
		{"verb": "Add", "wifi": {"ssid": "A Network", "security": "WPA2Personal", "passphrase": "aaaaaaapassword"}},
		{"verb": "Add", "wifi": {"ssid": "Corp", "security": "WPA2Enterprise", "eap": {"method": "PEAP"}, "scope": "User"}},
		{"verb": "Add", "wifi": {"ssid": "Lab", "security": "WPA2Enterprise", "eap": {"method": "EAP-TLS", "serverNames": ["radius.example.com"]}}}
	]`, false)
	assert.Empty(t, built.UnusableCommands)
	assert.Empty(t, wellFormedCommands(built.Profile))
	assert.Contains(t, built.Profile, "<LocURI>./Device/Vendor/MSFT/WiFi/Profile/A%20Network/WlanXml</LocURI>")
	assert.Contains(t, built.Profile, "<LocURI>./User/Vendor/MSFT/WiFi/Profile/Corp/WlanXml</LocURI>")
	assert.Equal(t, 3, strings.Count(built.Profile, "<Add>"))
	assert.Equal(t, []string{"Add the RADIUS server names and root CA thumbprint for Corp before deploying it, or users will be asked to trust the server's certificate when they first connect."}, built.DeliveryNotes)
}

func TestWindowsProfileReportsWiFiNetworksItCannotWrite(t *testing.T) {
	built := buildCommands(t, `[
		{"verb": "Add", "wifi": {"ssid": "Corp", "security": "WPA2Enterprise", "eap": {"method": "EAP-FAST"}}},
		{"verb": "Add", "wifi": {"ssid": "Corp", "security": "WPA2"}}
	]`, false)
	require.Len(t, built.UnusableCommands, 2)
	assert.Contains(t, built.UnusableCommands[0], "needs an EAP method of PEAP, TLS, TTLS, not FAST")
	assert.Contains(t, built.UnusableCommands[1], `The Wi-Fi network "Corp" could not be written`)
}

// Not in the JavaScript tests: the reasons for a Wi-Fi network that isn't one, which fleetdm.com's generator takes
// from its framework's input validation.
func TestWindowsProfileExplainsInvalidWiFiNetworks(t *testing.T) {
	for wifi, want := range map[string]string{ //nolint:gosec // Test Wi-Fi networks, not credentials.
		`{"security": "Open"}`:                                         `The Wi-Fi network undefined could not be written: "ssid" is required, but it was not defined.`,
		`{"ssid": null, "security": "Open"}`:                           "The Wi-Fi network null could not be written: Invalid \"ssid\":  Cannot use `null` for this required input.",
		`{"ssid": "", "security": "Open"}`:                             `The Wi-Fi network "" could not be written: Invalid "ssid":  Cannot use '' (empty string) for a required input.`,
		`{"ssid": "s", "security": "it's"}`:                            "The Wi-Fi network \"s\" could not be written: Invalid \"security\":\n  · Value (\"it's\") was not in the configured whitelist (Open, WPA2Personal, WPA3Personal, WPA3PersonalTransition, WPA2Enterprise, WPA3Enterprise, WPA3Enterprise192)",
		`{"ssid": {"a": 1}, "security": "x", "passphrase": {}}`:        "The Wi-Fi network {\"a\":1} could not be written: Invalid \"ssid\":\n  · Expecting a string, but got a dictionary.; Invalid \"security\":\n  · Value ('x') was not in the configured whitelist (Open, WPA2Personal, WPA3Personal, WPA3PersonalTransition, WPA2Enterprise, WPA3Enterprise, WPA3Enterprise192); Invalid \"passphrase\":\n  · Expecting a string, but got a dictionary.",
		`{"ssid": "s", "security": "WPA2Personal", "passphrase": [1]}`: "The Wi-Fi network \"s\" could not be written: Invalid \"passphrase\":\n  · Expecting a string, but got an array.",
	} {
		built := buildCommands(t, `[{"verb": "Add", "wifi": `+wifi+`}]`, false)
		assert.Equal(t, []string{want}, built.UnusableCommands, wifi)
	}

	// Numbers and booleans are taken as text, and a falsy passphrase as none.
	built := buildCommands(t, `[{"verb": "Add", "wifi": {"ssid": 1.5, "security": "WPA2Personal", "passphrase": 0}}]`, false)
	assert.Empty(t, built.UnusableCommands)
	assert.Equal(t, []EnforcedSetting{{Name: "WiFi/Profile/1.5", Value: "WPA2Personal"}}, built.SettingsEnforced)
	assert.NotContains(t, built.Profile, "sharedKey")
}

// fleetdm.com's framework turns a number JSON can't hold into 0 before the builder sees it.
func TestWindowsProfileTakesNumbersJSONCantHoldAsZero(t *testing.T) {
	built := buildCommands(t, `[{"verb": "Replace", "locURI": "./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera", "data": 1e400}]`, false)
	assert.Empty(t, built.UnusableCommands)
	assert.Contains(t, built.Profile, "<Data>0</Data>")
}
