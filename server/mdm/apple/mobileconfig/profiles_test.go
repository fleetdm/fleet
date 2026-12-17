package mobileconfig

import (
	"bytes"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"howett.net/plist"
)

func TestFleetdProfileTemplate(t *testing.T) {
	cases := []FleetdProfileOptions{
		{},
		{PayloadType: "", EnrollSecret: "", ServerURL: "", PayloadName: ""},
		{PayloadType: "test.example", EnrollSecret: "abc", ServerURL: "https://test.example", PayloadName: "test.example"},
		// markup in every field must round-trip as text, not inject keys
		{ // #nosec G101 - test data
			PayloadType:  `a"b'c&d`,
			EnrollSecret: "</string><key>Injected</key><string>x",
			ServerURL:    "https://fleet.example.com/?x=</string><key>Injected</key><string>yes&y=1",
			PayloadName:  "<b>name</b>",
		},
	}

	for _, c := range cases {
		// execute template
		var prof bytes.Buffer
		err := FleetdProfileTemplate.Execute(&prof, c)
		require.NoError(t, err)

		// unmarshal plist and check values
		var out map[string]any
		_, err = plist.Unmarshal(prof.Bytes(), &out)
		require.NoError(t, err)
		contents, ok := out["PayloadContent"].([]any)
		require.True(t, ok)
		pc, ok := contents[0].(map[string]any)
		require.True(t, ok)
		require.Equal(t, c.EnrollSecret, pc["EnrollSecret"])
		require.Equal(t, c.ServerURL, pc["FleetURL"])
		require.Equal(t, c.PayloadType, pc["PayloadType"])
		require.Equal(t, c.PayloadName, pc["PayloadDisplayName"])
		require.NotContains(t, pc, "Injected")
		// script execution is always enabled
		enableScripts, ok := pc["EnableScripts"].(bool)
		require.True(t, ok)
		require.True(t, enableScripts)

	}
}

func TestEntraEnterpriseSSOProfile(t *testing.T) {
	data, err := os.ReadFile("../../../../docs/solutions/macos/configuration-profiles/entra-enterprise-sso.mobileconfig")
	require.NoError(t, err)
	profile := Mobileconfig(data)
	_, err = profile.ParseConfigProfile()
	require.NoError(t, err)
	require.NoError(t, profile.ScreenPayloads(false))

	var config struct {
		PayloadContent []map[string]any
	}
	_, err = plist.Unmarshal(data, &config)
	require.NoError(t, err)
	require.Len(t, config.PayloadContent, 2)
	payload := config.PayloadContent[0]
	require.Equal(t, "com.apple.extensiblesso", payload["PayloadType"])
	require.Equal(t, "com.microsoft.CompanyPortalMac.ssoextension", payload["ExtensionIdentifier"])
	require.Equal(t, "UBF8T346G9", payload["TeamIdentifier"])
	require.Equal(t, "Redirect", payload["Type"])
	require.Contains(t, payload["URLs"], "https://login.microsoftonline.com")

	// Both the legacy and current Platform SSO settings must be absent.
	require.NotContains(t, payload, "AuthenticationMethod")
	require.NotContains(t, payload, "PlatformSSO")
	extension, ok := payload["ExtensionData"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "com.fleetdm.orbit", extension["AppAllowList"])
	require.EqualValues(t, 1, extension["browser_sso_interaction_enabled"])

	prefs := config.PayloadContent[1]
	require.Equal(t, "com.apple.ManagedClient.preferences", prefs["PayloadType"])
	require.Equal(t, map[string]any{
		"com.fleetdm.orbit": map[string]any{
			"Forced": []any{map[string]any{
				"mcx_preference_settings": map[string]any{"EnableEntraInteractiveSignIn": true},
			}},
		},
	}, prefs["PayloadContent"])
}
