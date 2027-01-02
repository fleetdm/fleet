package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/mdm/profilevalidation"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeLearnNodes(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "windows-csp-nodes.json")
	require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	return p
}

func TestAddWindowsLearnNodes(t *testing.T) {
	const content = `{"generatedAt": "2026-12-07T06:23:21.955Z", "nodes": [
		{"csp": "DeveloperSetup", "locUri": "./Device/Vendor/MSFT/DeveloperSetup/EnableDeveloperMode", "scopes": ["Device"], "format": "bool", "description": "ignored"},
		{"locUri": "./Vendor/MSFT/RemoteFind/MaximumAge", "scopes": ["Device"], "format": "int", "deprecated": true},
		{"locUri": "./Device/Vendor/MSFT/Kiosk/{KioskName}/{App Id}/AllowAnyApp", "scopes": ["Device"], "format": "bool"},
		{"locUri": "./Device/Vendor/MSFT/Policy/Config/Both/New", "scopes": ["Device", "User"], "format": "chr"},
		{"locUri": "./User/Vendor/MSFT/Policy/Config/User/Only", "scopes": ["User"], "format": "chr"},
		{"locUri": "./User/Vendor/MSFT/Policy/Config/User/Only", "scopes": ["User"], "format": "int"},

		{"locUri": "./Device/Vendor/MSFT/Policy/Config/Zip/BothScopes", "scopes": ["Device", "User"], "format": "chr"},
		{"locUri": "./Device/Vendor/MSFT/firewall/enablefirewall", "scopes": ["Device"], "format": "chr", "deprecated": true},
		{"locUri": "./Vendor/MSFT/WiFi/Profile/{SSID}/WlanXml", "scopes": ["Device"], "format": "chr"},
		{"locUri": "./Vendor/MSFT/WiFi/Profile/Example/WlanXml", "scopes": ["Device"], "format": "chr"}
	]}`
	device, user := profilevalidation.WindowsScopeDevice, profilevalidation.WindowsScopeUser
	node := func(format profilevalidation.WindowsFormat, scope profilevalidation.WindowsScope, source string) *profilevalidation.WindowsNode {
		return &profilevalidation.WindowsNode{Format: profilevalidation.WindowsFormats{format}, Scope: scope, Source: source}
	}
	zip := func() map[string]*profilevalidation.WindowsNode {
		return map[string]*profilevalidation.WindowsNode{
			// The DDF's catch-all for ingested policies mustn't make a missing policy look known.
			"./Device/Vendor/MSFT/Policy/Config/*/*": node("chr", device, profilevalidation.WindowsSourceWindows),
			// In the zip under one scope only.
			"./Device/Vendor/MSFT/Policy/Config/Zip/BothScopes": node("int", device, profilevalidation.WindowsSourceWindows),
			"./Vendor/MSFT/Firewall/EnableFirewall":             node("bool", device, profilevalidation.WindowsSourceWindows),
			"./Device/Vendor/MSFT/WiFi/Profile/*/WlanXml":       node("xml", device, profilevalidation.WindowsSourceWindows),
		}
	}
	schema := &profilevalidation.ProfileValidationSchema{Windows: zip()}

	got, err := addWindowsLearnNodes(t.Context(), slog.New(slog.DiscardHandler), writeLearnNodes(t, content), schema)
	require.NoError(t, err)
	assert.Equal(t, profilevalidation.WindowsLearnVersion{SHA256: sha256Hex([]byte(content)), GeneratedAt: "2026-12-07T06:23:21.955Z"}, got)

	learn := profilevalidation.WindowsSourceLearn
	want := zip()
	want["./Device/Vendor/MSFT/DeveloperSetup/EnableDeveloperMode"] = node("bool", device, learn)
	want["./Vendor/MSFT/RemoteFind/MaximumAge"] = node("int", device, learn)
	want["./Vendor/MSFT/RemoteFind/MaximumAge"].Deprecated = &profilevalidation.WindowsDeprecated{}
	want["./Device/Vendor/MSFT/Kiosk/*/*/AllowAnyApp"] = node("bool", device, learn)
	want["./Device/Vendor/MSFT/Policy/Config/Both/New"] = node("chr", device, learn)
	want["./User/Vendor/MSFT/Policy/Config/Both/New"] = node("chr", user, learn)
	want["./User/Vendor/MSFT/Policy/Config/User/Only"] = node("chr", user, learn)
	want["./User/Vendor/MSFT/Policy/Config/Zip/BothScopes"] = node("chr", user, learn)
	assert.Equal(t, want, schema.Windows)
}

func TestAddWindowsLearnNodesErrors(t *testing.T) {
	cases := []struct {
		name    string
		content string
		wantErr string
	}{
		{name: "not a LocURI", content: `{"nodes": [{"locUri": "Vendor/MSFT/X", "format": "int"}]}`, wantErr: `invalid node "Vendor/MSFT/X"`},
		{name: "placeholder inside a segment", content: `{"nodes": [{"locUri": "./Vendor/MSFT/X/id-{ID}", "format": "int"}]}`, wantErr: `invalid node "./Vendor/MSFT/X/id-{ID}"`},
		{name: "no format", content: `{"nodes": [{"locUri": "./Vendor/MSFT/X"}]}`, wantErr: `with format ""`},
		{name: "no nodes", content: `{"nodes": []}`, wantErr: "has no nodes"},
		{name: "invalid JSON", content: `{"nodes": [`, wantErr: "decode"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			schema := &profilevalidation.ProfileValidationSchema{Windows: map[string]*profilevalidation.WindowsNode{}}
			_, err := addWindowsLearnNodes(t.Context(), slog.New(slog.DiscardHandler), writeLearnNodes(t, c.content), schema)
			require.ErrorContains(t, err, c.wantErr)
		})
	}

	t.Run("missing file", func(t *testing.T) {
		_, err := addWindowsLearnNodes(t.Context(), slog.New(slog.DiscardHandler), filepath.Join(t.TempDir(), "missing.json"), &profilevalidation.ProfileValidationSchema{})
		require.ErrorContains(t, err, "read Learn node data")
	})
}
