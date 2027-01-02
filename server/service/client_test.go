package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/pkg/spec"
	"github.com/fleetdm/fleet/v4/server/contexts/redact"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExtractAppConfigMacOSCustomSettings(t *testing.T) {
	cases := []struct {
		desc string
		yaml string
		want []fleet.MDMProfileSpec
	}{
		{
			"no settings",
			`
apiVersion: v1
kind: config
spec:
`,
			nil,
		},
		{
			"no custom settings",
			`
apiVersion: v1
kind: config
spec:
  org_info:
    org_name: "Fleet"
  mdm:
    apple_settings:
`,
			nil,
		},
		{
			"empty custom settings",
			`
apiVersion: v1
kind: config
spec:
  org_info:
    org_name: "Fleet"
  mdm:
    apple_settings:
      configuration_profiles:
`,
			[]fleet.MDMProfileSpec{},
		},
		{
			"custom settings specified",
			`
apiVersion: v1
kind: config
spec:
  org_info:
    org_name: "Fleet"
  mdm:
    apple_settings:
      configuration_profiles:
        - path: "a"
          labels:
            - "foo"
            - bar
        - path: "b"
`,
			[]fleet.MDMProfileSpec{{Path: "a", Labels: []string{"foo", "bar"}}, {Path: "b"}},
		},
		{
			"empty paths are skipped",
			`
apiVersion: v1
kind: config
spec:
  org_info:
    org_name: "Fleet"
  mdm:
    apple_settings:
      configuration_profiles:
        - path: "a"
          labels:
        - path: ""
          labels:
            - "foo"
        - path: "c"
          labels:
            - baz
`,
			[]fleet.MDMProfileSpec{{Path: "a"}, {Path: "c", Labels: []string{"baz"}}},
		},
		{
			"old custom settings specified",
			`
apiVersion: v1
kind: config
spec:
  org_info:
    org_name: "Fleet"
  mdm:
    apple_settings:
      configuration_profiles:
        - "a"
        - "b"
`,
			[]fleet.MDMProfileSpec{{Path: "a"}, {Path: "b"}},
		},
		{
			"name and description on the legacy apply path",
			`
apiVersion: v1
kind: config
spec:
  org_info:
    org_name: "Fleet"
  mdm:
    apple_settings:
      configuration_profiles:
        - path: "a"
          name: "Wi-Fi"
          description: "Joins the office network"
        - path: "b"
`,
			[]fleet.MDMProfileSpec{{Path: "a", Name: "Wi-Fi", Description: "Joins the office network"}, {Path: "b"}},
		},
		{
			"old empty paths are skipped",
			`
apiVersion: v1
kind: config
spec:
  org_info:
    org_name: "Fleet"
  mdm:
    apple_settings:
      configuration_profiles:
        - "a"
        - ""
        - "c"
`,
			[]fleet.MDMProfileSpec{{Path: "a"}, {Path: "c"}},
		},
	}
	for _, c := range cases {
		t.Run(c.desc, func(t *testing.T) {
			specs, err := spec.GroupFromBytes([]byte(c.yaml))
			require.NoError(t, err)
			if specs.AppConfig != nil {
				// Legacy fleetctl apply
				got, err := extractAppCfgMacOSCustomSettings(specs.AppConfig)
				require.NoError(t, err)
				assert.Equal(t, c.want, got)

				// GitOps
				mdm, ok := specs.AppConfig.(map[string]interface{})["mdm"].(map[string]interface{})
				require.True(t, ok)
				typed := []fleet.MDMProfileSpec{{Path: "typed"}}
				mdm["apple_settings"] = fleet.GitOpsMacOSSettings{CustomSettings: typed}
				got, err = extractAppCfgMacOSCustomSettings(specs.AppConfig)
				require.NoError(t, err)
				assert.Equal(t, typed, got)
			}
		})
	}
}

func TestExtractMacOSAssetSpecs(t *testing.T) {
	// GitOps decodes apple_settings into a fleet.GitOpsMacOSSettings struct. Whenever
	// the struct is present, assets must be reconciled (a nil/empty asset set
	// clears existing assets), so the extractor returns a non-nil slice.
	t.Run("gitops struct, no assets => non-nil empty (reconcile to empty)", func(t *testing.T) {
		got := extractMacOSAssetSpecs(fleet.GitOpsMacOSSettings{CustomSettings: []fleet.MDMProfileSpec{{Path: "a"}}})
		require.NotNil(t, got)
		assert.Empty(t, got)
	})
	t.Run("gitops struct with assets", func(t *testing.T) {
		got := extractMacOSAssetSpecs(fleet.GitOpsMacOSSettings{Assets: []fleet.MDMProfileSpec{{Path: "x"}}})
		assert.Equal(t, []fleet.MDMProfileSpec{{Path: "x"}}, got)
	})
	t.Run("gitops struct pointer with assets", func(t *testing.T) {
		got := extractMacOSAssetSpecs(&fleet.GitOpsMacOSSettings{Assets: []fleet.MDMProfileSpec{{Path: "x"}}})
		assert.Equal(t, []fleet.MDMProfileSpec{{Path: "x"}}, got)
	})
	// Legacy fleetctl apply passes a raw map; there the assets key drives
	// behavior: absent means "leave untouched" (nil), present means reconcile.
	t.Run("legacy map, no assets key => nil (leave untouched)", func(t *testing.T) {
		got := extractMacOSAssetSpecs(map[string]any{"configuration_profiles": []any{}})
		assert.Nil(t, got)
	})
	t.Run("legacy map, empty assets => non-nil empty", func(t *testing.T) {
		got := extractMacOSAssetSpecs(map[string]any{"assets": []any{}})
		require.NotNil(t, got)
		assert.Empty(t, got)
	})
	t.Run("legacy map with assets", func(t *testing.T) {
		got := extractMacOSAssetSpecs(map[string]any{"assets": []any{map[string]any{"path": "x"}}})
		assert.Equal(t, []fleet.MDMProfileSpec{{Path: "x"}}, got)
	})
	t.Run("unrelated type => nil", func(t *testing.T) {
		assert.Nil(t, extractMacOSAssetSpecs("nope"))
	})
}

func TestExtractTmSpecsMDMAssets(t *testing.T) {
	cases := []struct {
		desc string
		spec string
		// want is the expected value keyed by team name; nil means the team must
		// be absent from the result map (assets left untouched).
		want map[string][]fleet.MDMProfileSpec
	}{
		{
			"apple_settings absent => untouched",
			`{"name":"T1","mdm":{}}`,
			nil,
		},
		{
			"apple_settings present, no assets => reconcile to empty (clear)",
			`{"name":"T1","mdm":{"apple_settings":{"configuration_profiles":[]}}}`,
			map[string][]fleet.MDMProfileSpec{"T1": {}},
		},
		{
			"apple_settings present, empty assets => reconcile to empty (clear)",
			`{"name":"T1","mdm":{"apple_settings":{"assets":[]}}}`,
			map[string][]fleet.MDMProfileSpec{"T1": {}},
		},
		{
			"apple_settings present with assets",
			`{"name":"T1","mdm":{"apple_settings":{"assets":[{"path":"x"}]}}}`,
			map[string][]fleet.MDMProfileSpec{"T1": {{Path: "x"}}},
		},
		{
			"empty team name => skipped",
			`{"name":"","mdm":{"apple_settings":{"assets":[]}}}`,
			nil,
		},
	}
	for _, c := range cases {
		t.Run(c.desc, func(t *testing.T) {
			got := extractTmSpecsMDMAssets([]json.RawMessage{json.RawMessage(c.spec)})
			assert.Equal(t, c.want, got)
		})
	}
}

func TestExtractAppConfigWindowsCustomSettings(t *testing.T) {
	cases := []struct {
		desc string
		yaml string
		want []fleet.MDMProfileSpec
	}{
		{
			"no settings",
			`
apiVersion: v1
kind: config
spec:
`,
			nil,
		},
		{
			"no custom settings",
			`
apiVersion: v1
kind: config
spec:
  org_info:
    org_name: "Fleet"
  mdm:
    windows_settings:
`,
			nil,
		},
		{
			"empty custom settings",
			`
apiVersion: v1
kind: config
spec:
  org_info:
    org_name: "Fleet"
  mdm:
    windows_settings:
      configuration_profiles:
`,
			[]fleet.MDMProfileSpec{},
		},
		{
			"custom settings specified",
			`
apiVersion: v1
kind: config
spec:
  org_info:
    org_name: "Fleet"
  mdm:
    windows_settings:
      configuration_profiles:
        - path: "a"
          labels:
            - "foo"
            - bar
        - path: "b"
`,
			[]fleet.MDMProfileSpec{{Path: "a", Labels: []string{"foo", "bar"}}, {Path: "b"}},
		},
		{
			"empty paths are skipped",
			`
apiVersion: v1
kind: config
spec:
  org_info:
    org_name: "Fleet"
  mdm:
    windows_settings:
      configuration_profiles:
        - path: "a"
          labels:
        - path: ""
          labels:
            - "foo"
        - path: "c"
          labels:
            - baz
`,
			[]fleet.MDMProfileSpec{{Path: "a"}, {Path: "c", Labels: []string{"baz"}}},
		},
		{
			"old custom settings specified",
			`
apiVersion: v1
kind: config
spec:
  org_info:
    org_name: "Fleet"
  mdm:
    windows_settings:
      configuration_profiles:
        - "a"
        - "b"
`,
			[]fleet.MDMProfileSpec{{Path: "a"}, {Path: "b"}},
		},
		{
			"old empty paths are skipped",
			`
apiVersion: v1
kind: config
spec:
  org_info:
    org_name: "Fleet"
  mdm:
    windows_settings:
      configuration_profiles:
        - "a"
        - ""
        - "c"
`,
			[]fleet.MDMProfileSpec{{Path: "a"}, {Path: "c"}},
		},
	}
	for _, c := range cases {
		t.Run(c.desc, func(t *testing.T) {
			specs, err := spec.GroupFromBytes([]byte(c.yaml))
			require.NoError(t, err)
			if specs.AppConfig != nil {
				// Legacy fleetctl apply
				got, err := extractAppCfgWindowsCustomSettings(specs.AppConfig)
				require.NoError(t, err)
				assert.Equal(t, c.want, got)

				// GitOps
				mdm, ok := specs.AppConfig.(map[string]interface{})["mdm"].(map[string]interface{})
				require.True(t, ok)
				windowsSettings := fleet.GitOpsWindowsSettings{}
				windowsSettings.CustomSettings = optjson.SetSlice(c.want)
				mdm["windows_settings"] = windowsSettings
				got, err = extractAppCfgWindowsCustomSettings(specs.AppConfig)
				require.NoError(t, err)
				assert.Equal(t, c.want, got)
			}
		})
	}
}

func TestExtractTeamSpecsMDMCustomSettings(t *testing.T) {
	cases := []struct {
		desc    string
		yaml    string
		want    map[string]profileSpecsByPlatform
		wantErr string
	}{
		{
			"no settings",
			`
apiVersion: v1
kind: fleet
spec:
  fleet:
`,
			nil,
			"",
		},
		{
			"no custom settings",
			`
apiVersion: v1
kind: fleet
spec:
  fleet:
    name: Fleet
    mdm:
      apple_settings:
      windows_settings:
---
apiVersion: v1
kind: fleet
spec:
  fleet:
    name: Fleet2
    mdm:
      apple_settings:
      windows_settings:
`,
			nil,
			"",
		},
		{
			"empty custom settings",
			`
apiVersion: v1
kind: fleet
spec:
  fleet:
    name: "Fleet"
    mdm:
      apple_settings:
        configuration_profiles:
      windows_settings:
        configuration_profiles:
      android_settings:
        configuration_profiles:
---
apiVersion: v1
kind: fleet
spec:
  fleet:
    name: "Fleet2"
    mdm:
      apple_settings:
        configuration_profiles:
      windows_settings:
        configuration_profiles:
      android_settings:
        configuration_profiles:
`,
			map[string]profileSpecsByPlatform{"Fleet": {windows: []fleet.MDMProfileSpec{}, macos: []fleet.MDMProfileSpec{}, android: []fleet.MDMProfileSpec{}}, "Fleet2": {windows: []fleet.MDMProfileSpec{}, macos: []fleet.MDMProfileSpec{}, android: []fleet.MDMProfileSpec{}}},
			"",
		},
		{
			"custom settings specified",
			`
apiVersion: v1
kind: fleet
spec:
  fleet:
    name: "Fleet"
    mdm:
      android_settings:
        configuration_profiles:
          - path: "e"
            labels:
              - "foo"
          - path: "f"
      apple_settings:
        configuration_profiles:
          - path: "a"
            labels:
              - "foo"
              - bar
          - path: "b"
      windows_settings:
        configuration_profiles:
           - path: "c"
           - path: "d"
             labels:
               - "foo"
               - baz
`,
			map[string]profileSpecsByPlatform{"Fleet": {
				macos: []fleet.MDMProfileSpec{
					{Path: "a", Labels: []string{"foo", "bar"}},
					{Path: "b"},
				},
				windows: []fleet.MDMProfileSpec{
					{Path: "c"},
					{Path: "d", Labels: []string{"foo", "baz"}},
				},
				android: []fleet.MDMProfileSpec{
					{Path: "e", Labels: []string{"foo"}},
					{Path: "f"},
				},
			}},
			"",
		},
		{
			"old custom settings specified",
			`
apiVersion: v1
kind: fleet
spec:
  fleet:
    name: "Fleet"
    mdm:
      apple_settings:
        configuration_profiles:
          - "a"
          - "b"
      windows_settings:
        configuration_profiles:
          - "c"
          - "d"
`,
			map[string]profileSpecsByPlatform{"Fleet": {
				macos: []fleet.MDMProfileSpec{{Path: "a"}, {Path: "b"}},
				windows: []fleet.MDMProfileSpec{
					{Path: "c"},
					{Path: "d"},
				},
			}},
			"",
		},
		{
			"invalid custom settings",
			`
apiVersion: v1
kind: fleet
spec:
  fleet:
    name: "Fleet"
    mdm:
      android_settings:
        configuration_profiles:
          - path: "e"
            labels:
              - "y"
          - path: ""
      apple_settings:
        configuration_profiles:
          - path: "a"
            labels:
              - "y"
          - path: ""
          - path: 42
            labels:
              - "x"
          - path: "c"
      windows_settings:
        configuration_profiles:
          - path: "x"
          - path: ""
            labels:
              - "x"
          - path: 24
          - path: "y"
`,
			nil,
			`fleet "Fleet": apple_settings.configuration_profiles: invalid value type`,
		},
		{
			"old invalid custom settings",
			`
apiVersion: v1
kind: fleet
spec:
  fleet:
    name: "Fleet"
    mdm:
      apple_settings:
        configuration_profiles:
          - "a"
          - ""
          - 42
          - "c"
      windows_settings:
        configuration_profiles:
          - "x"
          - ""
          - 24
          - "y"
`,
			nil,
			`fleet "Fleet": apple_settings.configuration_profiles: invalid value type`,
		},
	}
	for _, c := range cases {
		t.Run(c.desc, func(t *testing.T) {
			specs, err := spec.GroupFromBytes([]byte(c.yaml))
			require.NoError(t, err)
			if len(specs.Teams) > 0 {
				gotSpecs, err := extractTmSpecsMDMCustomSettings(specs.Teams)
				if c.wantErr != "" {
					require.ErrorContains(t, err, c.wantErr)
					return
				}
				require.NoError(t, err)
				for k, wantProfs := range c.want {
					gotProfs, ok := gotSpecs[k]
					require.True(t, ok)
					require.Equal(t, wantProfs.macos, gotProfs.macos)
					require.Equal(t, wantProfs.windows, gotProfs.windows)
					require.Equal(t, wantProfs.android, gotProfs.android)
				}
			}
		})
	}
}

func TestGetProfilesContents(t *testing.T) {
	tempDir := t.TempDir()
	darwinProfile := mobileconfigForTest("bar", "I")
	darwinProfileWithFooEnv := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array/>
	<key>PayloadDisplayName</key>
	<string>bar</string>
	<key>PayloadIdentifier</key>
	<string>123</string>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>123</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
	<key>someConfig</key>
	<integer>$FOO</integer>
</dict>
</plist>`
	windowsProfile := syncMLForTest("./some/path")
	windowsProfileWithBarEnv := `<Add>
  <Item>
    <Target>
      <LocURI>./some/path</LocURI>
    </Target>
  </Item>
</Add>
<Replace>
  <Item>
    <Target>
      <LocURI>${BAR}/some/path</LocURI>
    </Target>
  </Item>
</Replace>`
	androidProfile := []byte(`{
		"name": "My Profile",
		"modifyAccountsDisabled": true,
		"maximumTimeToLock": "1234567",
		"something": {"else": true},
		"anotherThing": null,
		"numeric": 12345,
		"decimal": 1.23,
		"aList": ["1", "2"]
	}`)

	tests := []struct {
		name              string
		baseDir           string
		macSetupFiles     [][2]string
		winSetupFiles     [][2]string
		androidSetupFiles [][2]string
		labels            []string
		environment       map[string]string
		expandEnv         bool
		expectError       bool
		want              []fleet.MDMProfileBatchPayload
		wantErr           string
	}{
		{
			name:    "invalid darwin xml",
			baseDir: tempDir,
			macSetupFiles: [][2]string{
				{"foo.mobileconfig", `<?xml version="1.0" encoding="UTF-8"?>`},
			},
			expectError: true,
			want:        []fleet.MDMProfileBatchPayload{{Name: "foo"}},
		},
		{
			name:    "windows, darwin and android files",
			baseDir: tempDir,
			macSetupFiles: [][2]string{
				{"bar.mobileconfig", string(darwinProfile)},
			},
			winSetupFiles: [][2]string{
				{"foo.xml", string(windowsProfile)},
			},
			androidSetupFiles: [][2]string{
				{"android.json", string(androidProfile)},
			},
			expectError: false,
			want: []fleet.MDMProfileBatchPayload{
				{Name: "foo", Contents: windowsProfile},
				{Name: "bar", Contents: darwinProfile},
				{Name: "android", Contents: androidProfile},
			},
		},
		{
			name:    "windows, darwin and android files with labels",
			baseDir: tempDir,
			macSetupFiles: [][2]string{
				{"bar.mobileconfig", string(darwinProfile)},
			},
			winSetupFiles: [][2]string{
				{"foo.xml", string(windowsProfile)},
			},
			androidSetupFiles: [][2]string{
				{"android.json", string(androidProfile)},
			},
			labels:      []string{"foo", "bar"},
			expectError: false,
			want: []fleet.MDMProfileBatchPayload{
				{Name: "foo", Contents: windowsProfile, Labels: []string{"foo", "bar"}},
				{Name: "bar", Contents: darwinProfile, Labels: []string{"foo", "bar"}},
				{Name: "android", Contents: androidProfile, Labels: []string{"foo", "bar"}},
			},
		},
		{
			name:    "darwin files with file name != PayloadDisplayName",
			baseDir: tempDir,
			macSetupFiles: [][2]string{
				{"bar.mobileconfig", string(darwinProfile)},
			},
			winSetupFiles: [][2]string{
				{"foo.xml", string(windowsProfile)},
			},
			expectError: false,
			want: []fleet.MDMProfileBatchPayload{
				{Name: "foo", Contents: windowsProfile},
				{Name: "bar", Contents: darwinProfile},
			},
		},
		{
			name:    "duplicate names across windows, darwin and android",
			baseDir: tempDir,
			macSetupFiles: [][2]string{
				{"bar.mobileconfig", string(mobileconfigForTest("baz", "I"))},
			},
			winSetupFiles: [][2]string{
				{"baz.xml", string(windowsProfile)},
			},
			androidSetupFiles: [][2]string{
				{"baz.json", string(androidProfile)},
			},
			expectError: true,
		},
		{
			name:    "duplicate windows file names",
			baseDir: tempDir,
			winSetupFiles: [][2]string{
				{"baz.xml", string(windowsProfile)},
				{"baz.xml", string(windowsProfile)},
			},
			expectError: true,
		},
		{
			name:    "duplicate android file names",
			baseDir: tempDir,
			androidSetupFiles: [][2]string{
				{"baz.json", string(androidProfile)},
				{"baz.json", string(androidProfile)},
			},
			expectError: true,
		},
		{
			name:    "with environment variables",
			baseDir: tempDir,
			macSetupFiles: [][2]string{
				{"bar.mobileconfig", darwinProfileWithFooEnv},
			},
			winSetupFiles: [][2]string{
				{"foo.xml", windowsProfileWithBarEnv},
			},
			environment: map[string]string{"FOO": "42", "BAR": "24"},
			expandEnv:   true,
			expectError: false,
			want: []fleet.MDMProfileBatchPayload{
				{
					Name: "bar",
					Contents: []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array/>
	<key>PayloadDisplayName</key>
	<string>bar</string>
	<key>PayloadIdentifier</key>
	<string>123</string>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>123</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
	<key>someConfig</key>
	<integer>42</integer>
</dict>
</plist>`),
				},
				{
					Name: "foo",
					Contents: []byte(`<Add>
  <Item>
    <Target>
      <LocURI>./some/path</LocURI>
    </Target>
  </Item>
</Add>
<Replace>
  <Item>
    <Target>
      <LocURI>24/some/path</LocURI>
    </Target>
  </Item>
</Replace>`),
				},
			},
		},
		{
			name:    "with environment variables but not set",
			baseDir: tempDir,
			macSetupFiles: [][2]string{
				{"bar.mobileconfig", darwinProfileWithFooEnv},
			},
			winSetupFiles: [][2]string{
				{"foo.xml", windowsProfileWithBarEnv},
			},
			environment: map[string]string{},
			expandEnv:   true,
			expectError: true,
		},
		{
			name:    "with unprocessable json",
			baseDir: tempDir,
			macSetupFiles: [][2]string{
				{"bar.json", string(windowsProfile)},
			},
			expectError: true,
			wantErr:     "Couldn't edit apple_settings.configuration_profiles (bar.json): Declaration profiles should include valid JSON",
		},
		{
			name:    "with unprocessable xml",
			baseDir: tempDir,
			winSetupFiles: [][2]string{
				{"bar.xml", string(darwinProfile)},
			},
			expectError: true,
			wantErr:     "Couldn't edit windows_settings.configuration_profiles (bar.xml): Windows configuration profiles can only have <Replace> or <Add> top level elements",
		},
		{
			name:    "with a profile that has no XML declaration",
			baseDir: tempDir,
			macSetupFiles: [][2]string{
				{"bar.mobileconfig", strings.TrimPrefix(string(darwinProfile), `<?xml version="1.0" encoding="UTF-8"?>`+"\n")},
			},
			expectError: true,
			wantErr:     "Couldn't edit apple_settings.configuration_profiles (bar.mobileconfig): " + mobileconfig.NoXMLDeclarationErrMsg,
		},
		{
			name:    "with unsupported extension",
			baseDir: tempDir,
			macSetupFiles: [][2]string{
				{"bar.cfg", string(darwinProfile)},
			},
			expectError: true,
			wantErr:     "Couldn't edit apple_settings.configuration_profiles (bar.cfg): macOS configuration profiles must be .mobileconfig or .json files",
		},
		{
			name:    "with FLEET_SECRET in data tag",
			baseDir: tempDir,
			macSetupFiles: [][2]string{
				{"cert.mobileconfig", `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array>
		<dict>
			<key>PayloadType</key>
			<string>com.apple.security.root</string>
			<key>PayloadVersion</key>
			<integer>1</integer>
			<key>PayloadIdentifier</key>
			<string>com.example.cert</string>
			<key>PayloadUUID</key>
			<string>11111111-2222-3333-4444-555555555555</string>
			<key>PayloadDisplayName</key>
			<string>Test Certificate</string>
			<key>PayloadContent</key>
			<data>$FLEET_SECRET_CERT_DATA</data>
		</dict>
	</array>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
	<key>PayloadIdentifier</key>
	<string>com.example.profile</string>
	<key>PayloadUUID</key>
	<string>aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee</string>
	<key>PayloadDisplayName</key>
	<string>Certificate Profile</string>
</dict>
</plist>`},
			},
			environment: map[string]string{
				"FLEET_SECRET_CERT_DATA": "VGVzdENlcnREYXRhQmFzZTY0", // "TestCertDataBase64" in base64
			},
			expandEnv:   true,
			expectError: false,
			want: []fleet.MDMProfileBatchPayload{
				{
					Name: "Certificate Profile",
					Contents: []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array>
		<dict>
			<key>PayloadType</key>
			<string>com.apple.security.root</string>
			<key>PayloadVersion</key>
			<integer>1</integer>
			<key>PayloadIdentifier</key>
			<string>com.example.cert</string>
			<key>PayloadUUID</key>
			<string>11111111-2222-3333-4444-555555555555</string>
			<key>PayloadDisplayName</key>
			<string>Test Certificate</string>
			<key>PayloadContent</key>
			<data>$FLEET_SECRET_CERT_DATA</data>
		</dict>
	</array>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
	<key>PayloadIdentifier</key>
	<string>com.example.profile</string>
	<key>PayloadUUID</key>
	<string>aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee</string>
	<key>PayloadDisplayName</key>
	<string>Certificate Profile</string>
</dict>
</plist>`),
				},
			},
		},
		{
			name:    "with FLEET_SECRET in PayloadDisplayName - should reject",
			baseDir: tempDir,
			macSetupFiles: [][2]string{
				{"secret_name.mobileconfig", `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
	<key>PayloadIdentifier</key>
	<string>com.example.profile</string>
	<key>PayloadUUID</key>
	<string>aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee</string>
	<key>PayloadDisplayName</key>
	<string>Profile $FLEET_SECRET_NAME</string>
</dict>
</plist>`},
			},
			environment: map[string]string{
				"FLEET_SECRET_NAME": "SecretProfileName",
			},
			expandEnv:   true,
			expectError: true,
			wantErr:     "PayloadDisplayName cannot contain FLEET_SECRET variables",
		},
		{
			name:    "with FLEET_VAR in profile - should not expand",
			baseDir: tempDir,
			macSetupFiles: [][2]string{
				{"fleet_var.mobileconfig", `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
	<key>PayloadIdentifier</key>
	<string>com.example.profile</string>
	<key>PayloadUUID</key>
	<string>aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee</string>
	<key>PayloadDisplayName</key>
	<string>Profile with FLEET_VAR</string>
	<key>SomeValue</key>
	<string>$FLEET_VAR_HOST_END_USER_IDP_USERNAME</string>
</dict>
</plist>`},
			},
			expandEnv:   true,
			expectError: false,
			want: []fleet.MDMProfileBatchPayload{
				{
					Name: "Profile with FLEET_VAR",
					Contents: []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
	<key>PayloadIdentifier</key>
	<string>com.example.profile</string>
	<key>PayloadUUID</key>
	<string>aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee</string>
	<key>PayloadDisplayName</key>
	<string>Profile with FLEET_VAR</string>
	<key>SomeValue</key>
	<string>$FLEET_VAR_HOST_END_USER_IDP_USERNAME</string>
</dict>
</plist>`),
				},
			},
		},
		{
			name:    "android files with env var should expand",
			baseDir: tempDir,
			androidSetupFiles: [][2]string{
				{"env_secrets.json", `{"name": "env secrets", "testKey": "$FOO"}`},
			},
			environment: map[string]string{
				"FOO": "testValue",
			},
			expandEnv: true,
			want: []fleet.MDMProfileBatchPayload{
				{
					Name:     "env_secrets",
					Contents: []byte(`{"name": "env secrets", "testKey": "testValue"}`),
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.expandEnv {
				if len(tt.environment) > 0 {
					for k, v := range tt.environment {
						os.Setenv(k, v)
					}
					t.Cleanup(func() {
						for k := range tt.environment {
							os.Unsetenv(k)
						}
					})
				}
			}
			macPaths := []fleet.MDMProfileSpec{}
			for _, fileSpec := range tt.macSetupFiles {
				filePath := filepath.Join(tempDir, fileSpec[0])
				require.NoError(t, os.WriteFile(filePath, []byte(fileSpec[1]), 0o644))
				macPaths = append(macPaths, fleet.MDMProfileSpec{Path: filePath, Labels: tt.labels})
			}

			winPaths := []fleet.MDMProfileSpec{}
			for _, fileSpec := range tt.winSetupFiles {
				filePath := filepath.Join(tempDir, fileSpec[0])
				require.NoError(t, os.WriteFile(filePath, []byte(fileSpec[1]), 0o644))
				winPaths = append(winPaths, fleet.MDMProfileSpec{Path: filePath, Labels: tt.labels})
			}

			androidPaths := []fleet.MDMProfileSpec{}
			for _, fileSpec := range tt.androidSetupFiles {
				filePath := filepath.Join(tempDir, fileSpec[0])
				require.NoError(t, os.WriteFile(filePath, []byte(fileSpec[1]), 0o644))
				androidPaths = append(androidPaths, fleet.MDMProfileSpec{Path: filePath, Labels: tt.labels})
			}

			profileContents, err := getProfilesContents(tt.baseDir, macPaths, winPaths, androidPaths, tt.expandEnv)

			if tt.expectError {
				require.Error(t, err)
				if tt.wantErr != "" {
					require.Contains(t, err.Error(), tt.wantErr)
				}
			} else {
				require.NoError(t, err)
				require.NotNil(t, profileContents)
				require.Len(t, profileContents, len(tt.want))
				require.ElementsMatch(t, tt.want, profileContents)
			}
		})
	}
}

func TestGetProfilesContentsActivation(t *testing.T) {
	tempDir := t.TempDir()

	activation := []byte(`{"Type":"com.apple.activation.simple","Identifier":"com.example.act","Payload":{"StandardConfigurations":["com.example.decl"]}}`)
	activationPath := filepath.Join(tempDir, "activation.json")
	require.NoError(t, os.WriteFile(activationPath, activation, 0o644))

	declPath := filepath.Join(tempDir, "decl.json")
	require.NoError(t, os.WriteFile(declPath,
		[]byte(`{"Type":"com.apple.configuration.passcode.settings","Identifier":"com.example.decl","Payload":{}}`), 0o644))

	mobileconfigPath := filepath.Join(tempDir, "profile.mobileconfig")
	require.NoError(t, os.WriteFile(mobileconfigPath, mobileconfigForTest("bar", "I"), 0o644))

	t.Run("declaration carries the activation contents", func(t *testing.T) {
		got, err := getProfilesContents(tempDir,
			[]fleet.MDMProfileSpec{{Path: declPath, Activation: activationPath}}, nil, nil, false)
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Equal(t, activation, got[0].Activation)
	})

	t.Run("no activation leaves the payload field empty", func(t *testing.T) {
		got, err := getProfilesContents(tempDir,
			[]fleet.MDMProfileSpec{{Path: declPath}}, nil, nil, false)
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Empty(t, got[0].Activation)
	})

	t.Run("mobileconfig with an activation is rejected", func(t *testing.T) {
		_, err := getProfilesContents(tempDir,
			[]fleet.MDMProfileSpec{{Path: mobileconfigPath, Activation: activationPath}}, nil, nil, false)
		require.Error(t, err)
		require.Contains(t, err.Error(), "activation is only supported for declaration (DDM) profiles")
	})

	t.Run("unreadable activation file reports the path", func(t *testing.T) {
		_, err := getProfilesContents(tempDir,
			[]fleet.MDMProfileSpec{{Path: declPath, Activation: filepath.Join(tempDir, "missing.json")}}, nil, nil, false)
		require.Error(t, err)
		require.Contains(t, err.Error(), "reading activation")
	})
}

func TestGitOpsErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	client, err := NewClient("https://foo.bar", true, "", "")
	require.NoError(t, err)

	tests := []struct {
		name    string
		rawJSON string
		wantErr string
	}{
		{
			name:    "invalid integrations value",
			rawJSON: `{ "integrations": false }`,
			wantErr: "org_settings.integrations",
		},
		{
			name:    "invalid integrations.ndes_scep_proxy key",
			rawJSON: `{ "integrations": { "ndes_scep_proxy": [] } }`,
			wantErr: "org_settings.integrations.ndes_scep_proxy is not supported",
		},
		{
			name:    "invalid certificate_authorities.ndes_scep_proxy value",
			rawJSON: `{ "integrations": null, "certificate_authorities": { "ndes_scep_proxy": [] } }`,
			wantErr: "org_settings.certificate_authorities.ndes_scep_proxy config is not a map",
		},
		// TODO(hca): add more tests for other certificate authority types
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := &spec.GitOps{}
			config.OrgSettings = make(map[string]interface{})
			// Signal that we don't want to send any labels.
			// This avoids this test attempting to make a request to the GetLabels endpoint.
			config.Labels = make([]*fleet.LabelSpec, 0)
			err = json.Unmarshal([]byte(tt.rawJSON), &config.OrgSettings)
			require.NoError(t, err)
			config.OrgSettings["secrets"] = []*fleet.EnrollSecret{}
			settings := fleet.IconGitOpsSettings{ConcurrentUpdates: 1, ConcurrentUploads: 1}
			_, err = client.DoGitOps(ctx, config, "/filename", nil, DoGitOpsOptions{}, nil, nil, nil, nil, nil, &settings)
			assert.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestResolvePolicySoftwareTitleID(t *testing.T) {
	// uintPtr keeps the test cases readable — no ptr package import needed here.
	uintPtr := func(v uint) *uint { return &v }

	byURL := map[string]uint{
		"https://example.com/pkg.pkg":      100,
		"https://example.com/in-house.pkg": 400, // in-house scenario: title map has it, installer map doesn't
	}
	byAppStoreID := map[string]uint{
		"com.example.app": 200,
		"COM.EXAMPLE.APP": 201,
		"9PLM9XGG6VKS":    202,
	}
	byHash := map[string]uint{
		"abc123hash":     100, // same title as the URL entry
		"different-hash": 999, // different title — used to test URL-over-hash precedence
		"in-house-hash":  401, // in-house scenario: title map has it, installer map doesn't
	}
	bySlug := map[string]uint{
		"some-fma-slug": 300,
	}
	installerIDsByURL := map[string]uint{
		"https://example.com/pkg.pkg": 500,
	}
	installerIDsByHash := map[string]uint{
		"abc123hash":     500,
		"different-hash": 501,
	}

	tests := []struct {
		name            string
		policy          *spec.GitOpsPolicySpec
		wantTitleID     uint
		wantInstallerID *uint
		wantResolved    bool
	}{
		{
			name: "URL lookup succeeds",
			policy: &spec.GitOpsPolicySpec{
				InstallSoftwareURL: "https://example.com/pkg.pkg",
				InstallSoftware: optjson.BoolOr[*spec.PolicyInstallSoftware]{
					IsOther: true,
					Other: &spec.PolicyInstallSoftware{
						HashSHA256: "abc123hash",
					},
				},
			},
			wantTitleID:     100,
			wantInstallerID: uintPtr(500),
			wantResolved:    true,
		},
		{
			name: "URL takes precedence over hash when both match different titles",
			policy: &spec.GitOpsPolicySpec{
				InstallSoftwareURL: "https://example.com/pkg.pkg",
				InstallSoftware: optjson.BoolOr[*spec.PolicyInstallSoftware]{
					IsOther: true,
					Other: &spec.PolicyInstallSoftware{
						HashSHA256: "different-hash",
					},
				},
			},
			wantTitleID:     100, // URL's title (100), not hash's title (999)
			wantInstallerID: uintPtr(500),
			wantResolved:    true,
		},
		{
			name: "URL lookup fails, hash fallback succeeds",
			policy: &spec.GitOpsPolicySpec{
				InstallSoftwareURL: "https://example.com/DIFFERENT-url.pkg",
				InstallSoftware: optjson.BoolOr[*spec.PolicyInstallSoftware]{
					IsOther: true,
					Other: &spec.PolicyInstallSoftware{
						HashSHA256: "abc123hash",
					},
				},
			},
			wantTitleID:     100,
			wantInstallerID: uintPtr(500),
			wantResolved:    true,
		},
		{
			name: "URL matches title map but not installer map (in-house app path)",
			policy: &spec.GitOpsPolicySpec{
				InstallSoftwareURL: "https://example.com/in-house.pkg",
				InstallSoftware: optjson.BoolOr[*spec.PolicyInstallSoftware]{
					IsOther: true,
					Other:   &spec.PolicyInstallSoftware{},
				},
			},
			wantTitleID:     400,
			wantInstallerID: nil,
			wantResolved:    true,
		},
		{
			name: "hash matches title map but not installer map (in-house app path)",
			policy: &spec.GitOpsPolicySpec{
				InstallSoftware: optjson.BoolOr[*spec.PolicyInstallSoftware]{
					IsOther: true,
					Other: &spec.PolicyInstallSoftware{
						HashSHA256: "in-house-hash",
					},
				},
			},
			wantTitleID:     401,
			wantInstallerID: nil,
			wantResolved:    true,
		},
		{
			name: "App Store ID lookup succeeds",
			policy: &spec.GitOpsPolicySpec{
				InstallSoftware: optjson.BoolOr[*spec.PolicyInstallSoftware]{
					IsOther: true,
					Other: &spec.PolicyInstallSoftware{
						AppStoreID: "com.example.app",
					},
				},
			},
			wantTitleID:     200,
			wantInstallerID: nil,
			wantResolved:    true,
		},
		{
			name: "lowercase Store ID finds the uppercase server ID",
			policy: &spec.GitOpsPolicySpec{
				InstallSoftware: optjson.BoolOr[*spec.PolicyInstallSoftware]{
					IsOther: true,
					Other: &spec.PolicyInstallSoftware{
						AppStoreID: "9plm9xgg6vks",
					},
				},
			},
			wantTitleID:     202,
			wantInstallerID: nil,
			wantResolved:    true,
		},
		{
			name: "FMA slug lookup succeeds",
			policy: &spec.GitOpsPolicySpec{
				InstallSoftware: optjson.BoolOr[*spec.PolicyInstallSoftware]{
					IsOther: true,
					Other: &spec.PolicyInstallSoftware{
						FleetMaintainedAppSlug: "some-fma-slug",
					},
				},
			},
			wantTitleID:     300,
			wantInstallerID: nil,
			wantResolved:    true,
		},
		{
			name: "all lookups fail",
			policy: &spec.GitOpsPolicySpec{
				InstallSoftwareURL: "https://example.com/nonexistent.pkg",
				InstallSoftware: optjson.BoolOr[*spec.PolicyInstallSoftware]{
					IsOther: true,
					Other: &spec.PolicyInstallSoftware{
						HashSHA256: "nonexistent-hash",
					},
				},
			},
			wantTitleID:     0,
			wantInstallerID: nil,
			wantResolved:    false,
		},
		{
			name: "hash-only policy (no URL)",
			policy: &spec.GitOpsPolicySpec{
				InstallSoftware: optjson.BoolOr[*spec.PolicyInstallSoftware]{
					IsOther: true,
					Other: &spec.PolicyInstallSoftware{
						HashSHA256: "abc123hash",
					},
				},
			},
			wantTitleID:     100,
			wantInstallerID: uintPtr(500),
			wantResolved:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			titleID, installerID, resolved := resolvePolicySoftwareTitleID(tt.policy, byURL, byAppStoreID, byHash, bySlug, installerIDsByURL, installerIDsByHash)
			require.Equal(t, tt.wantResolved, resolved)
			require.Equal(t, tt.wantTitleID, titleID)
			if tt.wantInstallerID == nil {
				require.Nil(t, installerID)
			} else {
				require.NotNil(t, installerID)
				require.Equal(t, *tt.wantInstallerID, *installerID)
			}
		})
	}
}

func TestGitOpsPoliciesUnresolvedFMAFailsApply(t *testing.T) {
	const slug = "druva-insync@govcloud/darwin"
	// The fleet's only installer belongs to another app on the same title.
	installers := []fleet.SoftwarePackageResponse{{
		TitleID:     new(uint(1)),
		InstallerID: 1,
		URL:         "https://example.com/inSync.dmg",
		HashSHA256:  "abc",
		Slug:        "druva-insync/darwin",
	}}

	tests := []struct {
		name   string
		policy *spec.GitOpsPolicySpec
	}{
		{
			name: "install_software",
			policy: &spec.GitOpsPolicySpec{
				Name: "Druva",
				InstallSoftware: optjson.BoolOr[*spec.PolicyInstallSoftware]{
					IsOther: true,
					Other:   &spec.PolicyInstallSoftware{FleetMaintainedAppSlug: slug},
				},
			},
		},
		{
			name: "patch policy",
			policy: &spec.GitOpsPolicySpec{
				Name:                   "Druva",
				Type:                   fleet.PolicyTypePatch,
				FleetMaintainedAppSlug: slug,
				ForcePatch:             true,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := &spec.GitOps{TeamID: new(uint(1)), TeamName: new("Workstations"), Policies: []*spec.GitOpsPolicySpec{tt.policy}}
			// Fails before the policies are applied, so no server is needed.
			err := (&Client{}).doGitOpsPolicies(config, installers, nil, nil, func(string, ...any) {}, false)
			require.ErrorContains(t, err, `policy "Druva": could not resolve software title ID for fleet_maintained_app_slug "`+slug+`"`)
		})
	}
}

func TestEnsureHistoricalDataDefaults(t *testing.T) {
	cases := []struct {
		name      string
		features  map[string]any
		wantErr   string
		wantValue map[string]any
	}{
		{
			name:      "missing key gets defaults",
			features:  map[string]any{},
			wantValue: map[string]any{"uptime": true, "vulnerabilities": true},
		},
		{
			name:      "nil value gets defaults",
			features:  map[string]any{"historical_data": nil},
			wantValue: map[string]any{"uptime": true, "vulnerabilities": true},
		},
		{
			name:      "partial map fills missing sub-keys",
			features:  map[string]any{"historical_data": map[string]any{"uptime": false}},
			wantValue: map[string]any{"uptime": false, "vulnerabilities": true},
		},
		{
			name:      "explicit values are preserved",
			features:  map[string]any{"historical_data": map[string]any{"uptime": false, "vulnerabilities": false}},
			wantValue: map[string]any{"uptime": false, "vulnerabilities": false},
		},
		{
			name:     "scalar value is rejected",
			features: map[string]any{"historical_data": true},
			wantErr:  "features.historical_data must be a map, got bool",
		},
		{
			name:     "list value is rejected",
			features: map[string]any{"historical_data": []any{"uptime"}},
			wantErr:  "features.historical_data must be a map, got []interface {}",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			err := ensureHistoricalDataDefaults(tt.features)
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantValue, tt.features["historical_data"])
		})
	}
}

func TestEnsureEntraConditionalAccessDefaults(t *testing.T) {
	cases := []struct {
		name         string
		integrations map[string]any
		wantErr      string
		wantValue    map[string]any
	}{
		{
			name:         "missing key turns both settings off",
			integrations: map[string]any{},
			wantValue:    map[string]any{"enable_ios_ipados": false, "require_additional_checks": false},
		},
		{
			name:         "nil value turns both settings off",
			integrations: map[string]any{"entra_conditional_access": nil},
			wantValue:    map[string]any{"enable_ios_ipados": false, "require_additional_checks": false},
		},
		{
			name:         "partial map turns the missing setting off",
			integrations: map[string]any{"entra_conditional_access": map[string]any{"enable_ios_ipados": true}},
			wantValue:    map[string]any{"enable_ios_ipados": true, "require_additional_checks": false},
		},
		{
			name:         "explicit values are preserved",
			integrations: map[string]any{"entra_conditional_access": map[string]any{"enable_ios_ipados": true, "require_additional_checks": true}},
			wantValue:    map[string]any{"enable_ios_ipados": true, "require_additional_checks": true},
		},
		{
			name:         "scalar value is rejected",
			integrations: map[string]any{"entra_conditional_access": true},
			wantErr:      "integrations.entra_conditional_access must be a map, got bool",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			err := ensureEntraConditionalAccessDefaults(tt.integrations)
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantValue, tt.integrations["entra_conditional_access"])
		})
	}
}

func TestApplySoftwareInstallersProgress(t *testing.T) {
	pkg := func(name string, status fleet.SoftwarePackageDownloadStatus) fleet.SoftwarePackageDownloadProgress {
		return fleet.SoftwarePackageDownloadProgress{Name: name, Status: status}
	}
	poll := func(status string, progress ...fleet.SoftwarePackageDownloadProgress) batchSetSoftwareInstallersResultResponse {
		return batchSetSoftwareInstallersResultResponse{Status: status, DownloadProgress: progress}
	}
	// Fakes the batch endpoints, handing out one scripted response per poll.
	newClient := func(t *testing.T, polls []batchSetSoftwareInstallersResultResponse) *Client {
		var mu sync.Mutex
		var polled int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == "POST" {
				_ = json.NewEncoder(w).Encode(batchSetSoftwareInstallersResponse{RequestUUID: "test-uuid"})
				return
			}
			mu.Lock()
			defer mu.Unlock()
			_ = json.NewEncoder(w).Encode(polls[min(polled, len(polls)-1)])
			polled++
		}))
		t.Cleanup(srv.Close)
		client, err := NewClient(srv.URL, true, "", "")
		require.NoError(t, err)
		client.SetToken("test-token")
		return client
	}

	processing, completed := fleet.BatchSetSoftwareInstallersStatusProcessing, fleet.BatchSetSoftwareInstallersStatusCompleted
	downloading, downloaded := fleet.SoftwarePackageDownloadStarted, fleet.SoftwarePackageDownloadFinished

	testCases := []struct {
		name      string
		polls     []batchSetSoftwareInstallersResultResponse
		wantLines []string
	}{
		{
			// A package keeps its entry for the rest of the batch, so a line that already
			// printed must not print again on the next poll.
			name: "prints each line once however often it polls",
			polls: []batchSetSoftwareInstallersResultResponse{
				poll(processing, pkg("zoom.pkg", downloading)),
				poll(processing, pkg("zoom.pkg", downloaded), pkg("slack.pkg", downloading)),
				poll(completed, pkg("zoom.pkg", downloaded), pkg("slack.pkg", downloaded)),
			},
			wantLines: []string{
				"[+] downloading software package - zoom.pkg ...",
				"[+] downloaded software package - zoom.pkg",
				"[+] downloading software package - slack.pkg ...",
				"[+] downloaded software package - slack.pkg",
			},
		},
		{
			// Fleet already has the bytes, so there is no download to report.
			name:  "a package already in storage reports the skip and no download",
			polls: []batchSetSoftwareInstallersResultResponse{poll(completed, pkg("zoom.pkg", fleet.SoftwarePackageDownloadSkipped))},
			wantLines: []string{
				"[+] skipped downloading the software package (already in storage) - zoom.pkg",
			},
		},
		{
			// The same maintained app for two platforms carries one name.
			name: "two packages sharing a name each report",
			polls: []batchSetSoftwareInstallersResultResponse{
				poll(processing, pkg("OneDrive", downloaded), pkg("OneDrive", downloading)),
				poll(completed, pkg("OneDrive", downloaded), pkg("OneDrive", downloaded)),
			},
			wantLines: []string{
				"[+] downloading software package - OneDrive ...",
				"[+] downloaded software package - OneDrive",
				"[+] downloading software package - OneDrive ...",
				"[+] downloaded software package - OneDrive",
			},
		},
		{
			name:  "packages the batch never downloads stay silent",
			polls: []batchSetSoftwareInstallersResultResponse{poll(completed, fleet.SoftwarePackageDownloadProgress{}, pkg("zoom.pkg", downloaded), fleet.SoftwarePackageDownloadProgress{})},
			wantLines: []string{
				"[+] downloading software package - zoom.pkg ...",
				"[+] downloaded software package - zoom.pkg",
			},
		},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			var lines []string
			logFn := func(format string, args ...any) {
				lines = append(lines, strings.TrimSuffix(fmt.Sprintf(format, args...), "\n"))
			}

			client := newClient(t, tt.polls)
			_, _, _, err := client.applySoftwareInstallers(nil, url.Values{}, false, logFn)
			require.NoError(t, err)
			require.Equal(t, tt.wantLines, lines)
		})
	}
}

func TestGetProfilesContentsDeployFlags(t *testing.T) {
	tempDir := t.TempDir()
	write := func(name string, contents []byte) string {
		p := filepath.Join(tempDir, name)
		require.NoError(t, os.WriteFile(p, contents, 0o644))
		return p
	}
	mobileconfigPath := write("profile.mobileconfig", mobileconfigForTest("bar", "I"))
	declPath := write("decl.json", []byte(`{"Type":"com.apple.configuration.passcode.settings","Identifier":"com.example.decl","Payload":{}}`))
	winPath := write("win.xml", syncMLForTest("./Foo/Bar"))
	androidPath := write("android.json", []byte(`{"cameraDisabled": true}`))

	t.Run("mobileconfig carries self_service", func(t *testing.T) {
		got, err := getProfilesContents(tempDir, []fleet.MDMProfileSpec{{Path: mobileconfigPath, SelfService: true}}, nil, nil, false)
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.True(t, got[0].SelfService)
		require.False(t, got[0].Hidden)
	})

	t.Run("hidden is carried for every platform", func(t *testing.T) {
		got, err := getProfilesContents(tempDir,
			[]fleet.MDMProfileSpec{{Path: mobileconfigPath, Hidden: true}, {Path: declPath, Hidden: true}},
			[]fleet.MDMProfileSpec{{Path: winPath, Hidden: true}},
			[]fleet.MDMProfileSpec{{Path: androidPath, Hidden: true}}, false)
		require.NoError(t, err)
		require.Len(t, got, 4)
		for _, p := range got {
			require.True(t, p.Hidden, p.Name)
			require.False(t, p.SelfService, p.Name)
		}
	})

	for name, specs := range map[string][3][]fleet.MDMProfileSpec{
		"decl.json":    {{{Path: declPath, SelfService: true}}, nil, nil},
		"win.xml":      {nil, {{Path: winPath, SelfService: true}}, nil},
		"android.json": {nil, nil, {{Path: androidPath, SelfService: true}}},
	} {
		t.Run("self_service rejected on "+name, func(t *testing.T) {
			_, err := getProfilesContents(tempDir, specs[0], specs[1], specs[2], false)
			require.ErrorContains(t, err, name)
			require.ErrorContains(t, err, SelfServiceUnsupportedProfileErrorMsg)
		})
	}

	t.Run("hidden with self_service is rejected", func(t *testing.T) {
		_, err := getProfilesContents(tempDir, []fleet.MDMProfileSpec{{Path: mobileconfigPath, SelfService: true, Hidden: true}}, nil, nil, false)
		require.ErrorContains(t, err, "hidden requires self_service to be false")
	})
}

func TestGetProfilesContentsNameAndDescription(t *testing.T) {
	tempDir := t.TempDir()
	macPath := filepath.Join(tempDir, "apple.mobileconfig")
	require.NoError(t, os.WriteFile(macPath, mobileconfigForTest("Payload Name", "com.test.named"), 0o644))
	winPath := filepath.Join(tempDir, "firewall.xml")
	require.NoError(t, os.WriteFile(winPath, syncMLForTest("./some/path"), 0o644))
	androidPath := filepath.Join(tempDir, "android.json")
	require.NoError(t, os.WriteFile(androidPath, []byte(`{"name": "android"}`), 0o644))

	got, err := getProfilesContents(tempDir,
		[]fleet.MDMProfileSpec{{Path: macPath, Name: "Custom Apple", Description: "apple desc"}},
		[]fleet.MDMProfileSpec{{Path: winPath, Description: "windows desc"}},
		[]fleet.MDMProfileSpec{{Path: androidPath, Name: "Custom Android"}},
		false)
	require.NoError(t, err)

	byName := make(map[string]fleet.MDMProfileBatchPayload, len(got))
	for _, p := range got {
		byName[p.Name] = p
	}
	// the YAML name replaces the PayloadDisplayName and the file name alike
	require.Contains(t, byName, "Custom Apple")
	require.Equal(t, "apple desc", byName["Custom Apple"].Description)
	require.Contains(t, byName, "firewall")
	require.Equal(t, "windows desc", byName["firewall"].Description)
	require.Contains(t, byName, "Custom Android")
	require.Empty(t, byName["Custom Android"].Description)

	// a YAML name colliding with another profile's name is still a duplicate
	_, err = getProfilesContents(tempDir,
		[]fleet.MDMProfileSpec{{Path: macPath, Name: "firewall"}},
		[]fleet.MDMProfileSpec{{Path: winPath}},
		nil, false)
	require.ErrorContains(t, err, "firewall")

	// a name of only spaces is refused, as the batch endpoint does, rather
	// than silently falling back to the derived name
	_, err = getProfilesContents(tempDir, nil,
		[]fleet.MDMProfileSpec{{Path: winPath, Name: "   "}}, nil, false)
	require.ErrorContains(t, err, "Profile name can't be empty.")
}

func TestCheckMDMRequirements(t *testing.T) {
	appConfig := func(premium, appleMDM, windowsMDM bool) *fleet.EnrichedAppConfig {
		ac := &fleet.EnrichedAppConfig{}
		ac.License = &fleet.LicenseInfo{Tier: fleet.TierFree}
		if premium {
			ac.License.Tier = fleet.TierPremium
		}
		ac.MDM.EnabledAndConfigured = appleMDM
		ac.MDM.WindowsEnabledAndConfigured = windowsMDM
		return ac
	}
	parse := func(t *testing.T, yml string) *spec.Group {
		specs, err := spec.GroupFromBytes([]byte(yml))
		require.NoError(t, err)
		return specs
	}

	cases := []struct {
		name    string
		yml     string
		config  *fleet.EnrichedAppConfig
		wantErr string
	}{
		{
			name: "nothing listed doesn't need the config",
			yml: `
apiVersion: v1
kind: config
spec:
  org_info:
    org_name: Fleet
`,
		},
		{
			name: "apple profiles need apple mdm",
			yml: `
apiVersion: v1
kind: config
spec:
  mdm:
    apple_settings:
      configuration_profiles: [{path: a.mobileconfig}]
`,
			config:  appConfig(true, false, true),
			wantErr: "Couldn't update apple_settings because MDM features aren't turned on",
		},
		{
			name: "windows profiles need windows mdm",
			yml: `
apiVersion: v1
kind: config
spec:
  mdm:
    windows_settings:
      configuration_profiles: [{path: a.xml}]
`,
			config:  appConfig(true, true, false),
			wantErr: "Couldn’t edit windows_settings.configuration_profiles",
		},
		{
			name: "windows mdm turned on in the same run",
			yml: `
apiVersion: v1
kind: config
spec:
  mdm:
    windows_mdm_enabled: true
    windows_settings:
      configuration_profiles: [{path: a.xml}]
`,
			config: appConfig(true, true, false),
		},
		{
			name: "fleet setup assistant needs premium",
			yml: `
apiVersion: v1
kind: fleet
spec:
  fleet:
    name: Workstations
    mdm:
      setup_experience:
        apple_setup_assistant: assistant.json
`,
			config:  appConfig(false, true, true),
			wantErr: `fleet "Workstations": setup_experience.apple_setup_assistant`,
		},
		{
			name: "fleet bootstrap package needs apple mdm",
			yml: `
apiVersion: v1
kind: fleet
spec:
  fleet:
    name: Workstations
    mdm:
      setup_experience:
        macos_bootstrap_package: https://example.com/bootstrap.pkg
`,
			config:  appConfig(true, false, true),
			wantErr: `fleet "Workstations": setup_experience.macos_bootstrap_package: macOS MDM isn't turned on`,
		},
		{
			name: "allowed",
			yml: `
apiVersion: v1
kind: config
spec:
  mdm:
    apple_settings:
      configuration_profiles: [{path: a.mobileconfig}]
    setup_experience:
      macos_bootstrap_package: https://example.com/bootstrap.pkg
      apple_setup_assistant: assistant.json
`,
			config: appConfig(true, true, false),
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var fetched bool
			err := checkMDMRequirements(parse(t, c.yml), func() (*fleet.EnrichedAppConfig, error) {
				fetched = true
				return c.config, nil
			})
			if c.wantErr != "" {
				require.ErrorContains(t, err, c.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, c.config != nil, fetched)
		})
	}
}

func TestSetAppStoreAppScripts(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
		return p
	}
	install := write("install.ps1", "Write-Host install")
	empty := write("empty.ps1", "")
	query := write("pre.yml", "- name: pre\n  query: SELECT 1 FROM os_version;\n")

	t.Run("only_keys_set_in_yaml_become_fields", func(t *testing.T) {
		payload := fleet.VPPBatchPayload{AppStoreID: "9NBLGGH4NNS1", Platform: fleet.WindowsPlatform}
		require.NoError(t, setAppStoreAppScripts(&payload, fleet.TeamSpecAppStoreAppVersion{
			InstallScript:     fleet.TeamSpecSoftwareAsset{Path: install},
			PreInstallQuery:   fleet.TeamSpecSoftwareAsset{Path: query},
			PostInstallScript: fleet.TeamSpecSoftwareAsset{Path: empty},
		}))
		require.NotNil(t, payload.InstallScript)
		assert.Equal(t, "Write-Host install", *payload.InstallScript)
		require.NotNil(t, payload.PreInstallQuery)
		assert.Equal(t, "SELECT 1 FROM os_version;", *payload.PreInstallQuery)
		require.NotNil(t, payload.PostInstallScript)
		assert.Empty(t, *payload.PostInstallScript)
		assert.Nil(t, payload.UninstallScript)

		b, err := json.Marshal(payload)
		require.NoError(t, err)
		assert.Contains(t, string(b), `"install_script":"Write-Host install"`)
		assert.Contains(t, string(b), `"post_install_script":""`)
		assert.NotContains(t, string(b), "uninstall_script")
	})

	t.Run("no_keys_leave_fields_nil", func(t *testing.T) {
		payload := fleet.VPPBatchPayload{AppStoreID: "1091189122", Platform: fleet.IOSPlatform}
		require.NoError(t, setAppStoreAppScripts(&payload, fleet.TeamSpecAppStoreAppVersion{}))
		assert.Nil(t, payload.InstallScript)
		assert.Nil(t, payload.UninstallScript)
		assert.Nil(t, payload.PreInstallQuery)
		assert.Nil(t, payload.PostInstallScript)
	})

	t.Run("errors_name_the_app_and_path", func(t *testing.T) {
		missing := filepath.Join(dir, "missing.ps1")
		payload := fleet.VPPBatchPayload{AppStoreID: "9NBLGGH4NNS1", Platform: fleet.WindowsPlatform}
		err := setAppStoreAppScripts(&payload, fleet.TeamSpecAppStoreAppVersion{
			UninstallScript: fleet.TeamSpecSoftwareAsset{Path: missing},
		})
		require.ErrorContains(t, err, fmt.Sprintf("Couldn't edit software (9NBLGGH4NNS1). Unable to read uninstall script file %s", missing))

		err = setAppStoreAppScripts(&payload, fleet.TeamSpecAppStoreAppVersion{
			PreInstallQuery: fleet.TeamSpecSoftwareAsset{Path: filepath.Join(dir, "missing.yml")},
		})
		require.ErrorContains(t, err, fmt.Sprintf("Couldn't edit software (9NBLGGH4NNS1). Unable to read pre-install query file %s", filepath.Join(dir, "missing.yml")))

		twoQueries := write("two.yml", "- name: a\n  query: SELECT 1;\n- name: b\n  query: SELECT 2;\n")
		err = setAppStoreAppScripts(&payload, fleet.TeamSpecAppStoreAppVersion{
			PreInstallQuery: fleet.TeamSpecSoftwareAsset{Path: twoQueries},
		})
		require.ErrorContains(t, err, fmt.Sprintf("Couldn't edit software (9NBLGGH4NNS1). Pre-install query YAML file %s should have only one query.", twoQueries))

		badYAML := write("bad.yml", "- name: a\n  query: [unclosed\n")
		err = setAppStoreAppScripts(&payload, fleet.TeamSpecAppStoreAppVersion{
			PreInstallQuery: fleet.TeamSpecSoftwareAsset{Path: badYAML},
		})
		require.ErrorContains(t, err, fmt.Sprintf("Couldn't edit software (9NBLGGH4NNS1). Unable to parse pre-install query YAML file %s", badYAML))

		unsetVar := write("unset.yml", "- name: a\n  query: SELECT '$STORE_QUERY_TEST_UNSET_VAR';\n")
		err = setAppStoreAppScripts(&payload, fleet.TeamSpecAppStoreAppVersion{
			PreInstallQuery: fleet.TeamSpecSoftwareAsset{Path: unsetVar},
		})
		require.ErrorContains(t, err, fmt.Sprintf("Couldn't edit software (9NBLGGH4NNS1). Unable to expand environment variable in YAML file %s", unsetVar))
	})
}

func TestMatchAppStoreAppCustomIconsStoreIDCase(t *testing.T) {
	request := []fleet.VPPBatchPayload{
		{AppStoreID: "9nblggh4nns1", Platform: fleet.WindowsPlatform, IconPath: "/icons/store.png", IconHash: "storehash"},
		{AppStoreID: "1091189122", Platform: fleet.IOSPlatform, IconPath: "/icons/ios.png", IconHash: "ioshash"},
	}
	response := []fleet.VPPAppResponse{
		{AppStoreID: "9NBLGGH4NNS1", Platform: fleet.WindowsPlatform},
		{AppStoreID: "1091189122", Platform: fleet.IOSPlatform},
	}
	got := matchAppStoreAppCustomIcons(request, response)
	assert.Equal(t, "/icons/store.png", got[0].LocalIconPath)
	assert.Equal(t, "storehash", got[0].LocalIconHash)
	assert.Equal(t, "/icons/ios.png", got[1].LocalIconPath)
}

func TestGetAppStoreAppConfigWindows(t *testing.T) {
	_, err := getAppStoreAppConfig(string(fleet.WindowsPlatform), "")
	require.NoError(t, err)

	_, err = getAppStoreAppConfig(string(fleet.WindowsPlatform), filepath.Join(t.TempDir(), "config.json"))
	require.EqualError(t, err, "Microsoft Store apps don't support configurations.")
}

func TestApplyGroupRejectsWindowsAppStoreAppConfiguration(t *testing.T) {
	c, err := NewClient("https://127.0.0.1:1", true, "", "")
	require.NoError(t, err)
	specs := &spec.Group{Teams: []json.RawMessage{json.RawMessage(`{"name": "Store", "software": {"app_store_apps": [
		{"app_store_id": "9NBLGGH4NNS1", "platform": "windows", "configuration": {"path": "config.json"}}
	]}}`)}}
	_, _, _, _, err = c.ApplyGroup(t.Context(), false, specs, "", nil, nil, fleet.ApplyClientSpecOptions{}, nil, nil, nil, nil, nil)
	require.EqualError(t, err, "Couldn't edit app store app (9NBLGGH4NNS1). Reading configuration config.json: Microsoft Store apps don't support configurations.")
}

func TestClientDebugOutputRedactsJSONEncodedSecrets(t *testing.T) {
	const secret = "p&ss<x>"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.Copy(w, r.Body)
	}))
	defer srv.Close()

	var buf strings.Builder
	c, err := NewClient(srv.URL, true, "", "",
		SetClientErrorWriter(redact.Writer(&buf, []string{secret})),
		EnableClientDebug(),
	)
	require.NoError(t, err)
	c.SetToken("token")

	_ = c.SaveSecretVariables([]fleet.SecretVariable{{Name: "PASSWORD", Value: secret}}, true)

	out := buf.String()
	require.Contains(t, out, redact.Placeholder)
	for _, leaked := range []string{"p&ss", `p\u0026ss`, `\u003cx\u003e`, "<x>"} {
		require.NotContains(t, out, leaked)
	}
}

func TestAndroidCertificateCAs(t *testing.T) {
	t.Parallel()
	scep := string(fleet.CATypeCustomSCEPProxy)
	listed := []*fleet.CertificateAuthoritySummary{
		{ID: 1, Name: "KEPT", Type: scep},
		{ID: 2, Name: "DROPPED", Type: scep},
		{ID: 3, Name: "RETYPED", Type: scep},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/latest/fleet/certificate_authorities", r.URL.Path)
		assert.NoError(t, json.NewEncoder(w).Encode(listCertificateAuthoritiesResponse{CertificateAuthorities: listed}))
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(srv.URL, true, "", "")
	require.NoError(t, err)
	client.SetToken("test-token")

	saved := make(map[string]*fleet.CertificateAuthoritySummary, len(listed))
	for _, ca := range listed {
		saved[ca.Name] = ca
	}
	// The CAs in default.yml. KEPT is renamed in case only, which the server saves as an update, and padded the way YAML can leave
	// a name.
	incoming := &fleet.TeamSpecsDryRunAssumptions{CertificateAuthorities: &fleet.GroupedCertificateAuthorities{
		CustomScepProxy: []fleet.CustomSCEPProxyCA{{Name: " kept "}, {Name: "NEW"}},
		DigiCert:        []fleet.DigiCertCA{{Name: "RETYPED"}},
	}}
	for _, tc := range []struct {
		name        string
		dryRun      bool
		assumptions *fleet.TeamSpecsDryRunAssumptions
		want        map[string]*fleet.CertificateAuthoritySummary
	}{
		{name: "real run uses the saved CAs", assumptions: incoming, want: saved},
		{name: "dry run that sets no CAs uses the saved CAs", dryRun: true, assumptions: &fleet.TeamSpecsDryRunAssumptions{}, want: saved},
		{
			// A CA keeps its ID unless the run adds it or changes its type.
			name: "dry run uses the CAs the run sets", dryRun: true, assumptions: incoming,
			want: map[string]*fleet.CertificateAuthoritySummary{
				"kept":    {ID: 1, Name: "kept", Type: scep},
				"NEW":     {Name: "NEW", Type: scep},
				"RETYPED": {Name: "RETYPED", Type: string(fleet.CATypeDigiCert)},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cas, err := client.androidCertificateCAs(tc.dryRun, tc.assumptions)
			require.NoError(t, err)
			require.Equal(t, tc.want, cas)
		})
	}
}
