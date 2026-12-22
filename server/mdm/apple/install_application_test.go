package apple_mdm

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/removednames"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/stretchr/testify/require"
	"howett.net/plist"
)

func TestBuildInstallApplicationCommand_VPP(t *testing.T) {
	const commandUUID = "abc-123"
	cases := []struct {
		name     string
		params   InstallApplicationParams
		wantMgmt int
		wantHas  []string
		wantNot  []string
	}{
		{
			name: "iOS VPP, no configuration → ManagementFlags=1, iTunesStoreID, no Configuration key",
			params: InstallApplicationParams{
				CommandUUID:   commandUUID,
				HostPlatform:  "ios",
				ITunesStoreID: "12345",
			},
			wantMgmt: 1,
			wantHas:  []string{"<key>iTunesStoreID</key>", "<integer>12345</integer>", commandUUID},
			wantNot:  []string{"<key>Configuration</key>", "<key>ManifestURL</key>"},
		},
		{
			name: "iPadOS VPP with configuration → Configuration dict injected",
			params: InstallApplicationParams{
				CommandUUID:   commandUUID,
				HostPlatform:  "ipados",
				ITunesStoreID: "67890",
				Configuration: []byte("<dict><key>K</key><string>v</string></dict>"),
			},
			wantMgmt: 1,
			wantHas: []string{
				"<key>Configuration</key>",
				"<key>K</key>",
				"<string>v</string>",
				"<key>iTunesStoreID</key>",
			},
		},
		{
			name: "macOS VPP with configuration → Configuration silently dropped",
			params: InstallApplicationParams{
				CommandUUID:   commandUUID,
				HostPlatform:  "darwin",
				ITunesStoreID: "11111",
				Configuration: []byte("<dict><key>K</key><string>should-not-leak</string></dict>"),
			},
			wantMgmt: 0,
			wantHas:  []string{"<key>iTunesStoreID</key>"},
			wantNot:  []string{"<key>Configuration</key>", "should-not-leak"},
		},
		{
			name: "iOS in-house with configuration → ManifestURL + Configuration injected",
			params: InstallApplicationParams{
				CommandUUID:   commandUUID,
				HostPlatform:  "ios",
				ManifestURL:   "https://fleet.example.com/manifest",
				Configuration: []byte("<dict><key>K</key><string>v</string></dict>"),
			},
			wantMgmt: 1,
			wantHas: []string{
				"<key>ManifestURL</key>",
				"<string>https://fleet.example.com/manifest</string>",
				"<key>Configuration</key>",
				"<key>K</key>",
				"<string>v</string>",
			},
			wantNot: []string{"<key>iTunesStoreID</key>"},
		},
		{
			name: "iOS VPP with empty configuration bytes → key omitted (clear semantics)",
			params: InstallApplicationParams{
				CommandUUID:   commandUUID,
				HostPlatform:  "ios",
				ITunesStoreID: "55555",
				Configuration: []byte{},
			},
			wantMgmt: 1,
			wantNot:  []string{"<key>Configuration</key>"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			outBytes, err := BuildInstallApplicationCommand(c.params)
			require.NoError(t, err)
			out := string(outBytes)

			// Roundtrip through the plist parser to confirm we always emit a
			// well-formed XML plist regardless of inputs. This is the same
			// shape Apple MDM accepts; if this fails, devices will reject.
			var anything any
			format, err := plist.Unmarshal([]byte(out), &anything)
			require.NoError(t, err, "output must be a valid plist")
			require.Equal(t, plist.XMLFormat, format, "output must be XML plist (not binary/OpenStep)")

			for _, s := range c.wantHas {
				require.Contains(t, out, s, "expected to contain %q", s)
			}
			for _, s := range c.wantNot {
				require.NotContains(t, out, s, "did not expect %q in output", s)
			}
			require.Contains(t, out,
				"<integer>"+strconv.Itoa(c.wantMgmt)+"</integer>",
				"ManagementFlags should be %d", c.wantMgmt)
			require.Contains(t, out, "<string>"+commandUUID+"</string>")
		})
	}
}

func TestBuildInstallApplicationCommand_UserEnrollmentOmitsChangeManagementState(t *testing.T) {
	// Apple rejects ChangeManagementState on the Account-Driven User Enrollment
	// channel. The builder must omit the key when IsUserEnrollment is set.
	cases := []struct {
		name             string
		isUserEnrollment bool
		wantContains     bool
	}{
		{"managed enrollment includes ChangeManagementState", false, true},
		{"user enrollment omits ChangeManagementState", true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			outBytes, err := BuildInstallApplicationCommand(InstallApplicationParams{
				CommandUUID:      "uuid-1",
				HostPlatform:     "ios",
				ITunesStoreID:    "1",
				IsUserEnrollment: c.isUserEnrollment,
			})
			require.NoError(t, err)
			out := string(outBytes)
			if c.wantContains {
				require.Contains(t, out, "<key>ChangeManagementState</key>")
			} else {
				require.NotContains(t, out, "<key>ChangeManagementState</key>")
			}
			// In either case the output must still be a valid plist.
			var parsed map[string]any
			_, err = plist.Unmarshal([]byte(out), &parsed)
			require.NoError(t, err)
		})
	}
}

func TestBuildInstallApplicationCommand_FullPlistDocumentNormalized(t *testing.T) {
	fullDoc := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>ServerURL</key>
	<string>https://example.com</string>
</dict>
</plist>`)

	outBytes, err := BuildInstallApplicationCommand(InstallApplicationParams{
		CommandUUID:   "uuid",
		HostPlatform:  "ios",
		ITunesStoreID: "1",
		Configuration: fullDoc,
	})
	require.NoError(t, err)
	out := string(outBytes)

	var parsed map[string]any
	_, err = plist.Unmarshal([]byte(out), &parsed)
	require.NoError(t, err, "output with full-doc config must be a valid plist")
	require.Equal(t, 1, strings.Count(out, "<?xml"), "only one XML declaration allowed")
	require.Equal(t, 1, strings.Count(out, "<plist"), "only one <plist> element allowed")

	cmd := parsed["Command"].(map[string]any)
	cfgDict, ok := cmd["Configuration"].(map[string]any)
	require.True(t, ok, "Configuration value should be a dict")
	require.Equal(t, "https://example.com", cfgDict["ServerURL"])
}

func TestBuildInstallApplicationCommand_ConfigurationOuterDictPreserved(t *testing.T) {
	// The validator stores the bytes including the outer <dict>...</dict>.
	// Builder must nest that dict as the Configuration value:
	//   <key>Configuration</key><dict>...</dict>
	cfg := []byte(`<dict>
	<key>ServerURL</key>
	<string>https://example.com</string>
</dict>`)

	outBytes, err := BuildInstallApplicationCommand(InstallApplicationParams{
		CommandUUID:   "uuid",
		HostPlatform:  "ios",
		ITunesStoreID: "1",
		Configuration: cfg,
	})
	require.NoError(t, err)
	out := string(outBytes)

	// The Configuration value should be the stored dict, not double-wrapped.
	configIdx := strings.Index(out, "<key>Configuration</key>")
	require.NotEqual(t, -1, configIdx, "Configuration key present")
	tail := out[configIdx:]
	require.Contains(t, tail, "<key>ServerURL</key>")
	require.Contains(t, tail, "<string>https://example.com</string>")

	// Re-parse and verify Configuration is a nested dict, not a string.
	var parsed map[string]any
	_, err = plist.Unmarshal([]byte(out), &parsed)
	require.NoError(t, err)
	cmd, ok := parsed["Command"].(map[string]any)
	require.True(t, ok, "Command should be a dict")
	cfgVal, ok := cmd["Configuration"]
	require.True(t, ok, "Configuration key should be present")
	cfgDict, ok := cfgVal.(map[string]any)
	require.True(t, ok, "Configuration value should be a dict, got %T", cfgVal)
	require.Equal(t, "https://example.com", cfgDict["ServerURL"])
}

func TestSubstituteFleetVarsInAppConfig(t *testing.T) {
	ctx := context.Background()
	host := AppConfigSubstitutionHost{
		UUID:           "host-uuid-1",
		HardwareSerial: "ABC123",
		Platform:       "ios",
	}

	// emptyDS is a non-nil placeholder for paths that don't actually consult
	// the datastore (host-only variables). The nilaway linter treats nil
	// arguments as nilable through the call chain even when the called branch
	// can never dereference them, so always pass a real mock.
	emptyDS := new(mock.Store)

	t.Run("no config returns nil error", func(t *testing.T) {
		got, err := SubstituteFleetVarsInAppConfig(ctx, emptyDS, nil, host)
		require.NoError(t, err)
		require.Nil(t, got)
	})

	t.Run("config without variables returns unchanged", func(t *testing.T) {
		cfg := []byte(`<dict><key>K</key><string>plain</string></dict>`)
		got, err := SubstituteFleetVarsInAppConfig(ctx, emptyDS, cfg, host)
		require.NoError(t, err)
		require.Equal(t, cfg, got)
	})

	t.Run("HOST_UUID substituted", func(t *testing.T) {
		cfg := []byte(`<dict><key>K</key><string>$FLEET_VAR_HOST_UUID</string></dict>`)
		got, err := SubstituteFleetVarsInAppConfig(ctx, emptyDS, cfg, host)
		require.NoError(t, err)
		require.Contains(t, string(got), "host-uuid-1")
		require.NotContains(t, string(got), "$FLEET_VAR_HOST_UUID")
	})

	t.Run("HOST_HARDWARE_SERIAL substituted", func(t *testing.T) {
		cfg := []byte(`<dict><key>K</key><string>${FLEET_VAR_HOST_HARDWARE_SERIAL}</string></dict>`)
		got, err := SubstituteFleetVarsInAppConfig(ctx, emptyDS, cfg, host)
		require.NoError(t, err)
		require.Contains(t, string(got), "ABC123")
	})

	t.Run("HOST_PLATFORM darwin maps to macos", func(t *testing.T) {
		darwinHost := host
		darwinHost.Platform = "darwin"
		cfg := []byte(`<dict><key>K</key><string>$FLEET_VAR_HOST_PLATFORM</string></dict>`)
		got, err := SubstituteFleetVarsInAppConfig(ctx, emptyDS, cfg, darwinHost)
		require.NoError(t, err)
		require.Contains(t, string(got), "macos")
	})

	t.Run("removed HOST_END_USER_EMAIL_IDP is unresolvable with its Fleet 5 message", func(t *testing.T) {
		cfg := []byte(`<dict><key>K</key><string>$FLEET_VAR_HOST_END_USER_EMAIL_IDP</string></dict>`)
		got, err := SubstituteFleetVarsInAppConfig(ctx, emptyDS, cfg, host)
		require.ErrorIs(t, err, ErrUnresolvableAppConfigVar)
		require.EqualError(t, err, `The "$FLEET_VAR_HOST_END_USER_EMAIL_IDP" variable is not available anymore. `+
			`What to use instead: `+removednames.GuideURL)
		require.Nil(t, got)
	})

	t.Run("XML special chars in substituted value are escaped", func(t *testing.T) {
		specialHost := host
		specialHost.HardwareSerial = "a&b<c"
		cfg := []byte(`<dict><key>K</key><string>$FLEET_VAR_HOST_HARDWARE_SERIAL</string></dict>`)
		got, err := SubstituteFleetVarsInAppConfig(ctx, emptyDS, cfg, specialHost)
		require.NoError(t, err)
		// Round-trip the resulting XML through the plist parser; if escaping
		// is broken the parser will fail or decode incorrectly.
		var parsed map[string]any
		_, perr := plist.Unmarshal(got, &parsed)
		require.NoError(t, perr)
		require.Equal(t, "a&b<c", parsed["K"])
	})

	t.Run("custom host vital expanded for the host after Fleet variables", func(t *testing.T) {
		ds := new(mock.Store)
		ds.ExpandCustomHostVitalsFunc = func(ctx context.Context, hostID uint, document string) (string, error) {
			require.Equal(t, uint(42), hostID)
			require.Contains(t, document, "<string>ABC123</string>")
			return strings.ReplaceAll(document, "$FLEET_HOST_VITAL_7", "tag-1"), nil
		}
		vitalHost := host
		vitalHost.HostID = 42
		cfg := []byte(`<dict><key>S</key><string>$FLEET_VAR_HOST_HARDWARE_SERIAL</string><key>V</key><string>$FLEET_HOST_VITAL_7</string></dict>`)
		got, err := SubstituteFleetVarsInAppConfig(ctx, ds, cfg, vitalHost)
		require.NoError(t, err)
		require.Equal(t, `<dict><key>S</key><string>ABC123</string><key>V</key><string>tag-1</string></dict>`, string(got))
	})

	t.Run("custom host vital without a value for the host is unresolvable", func(t *testing.T) {
		ds := new(mock.Store)
		ds.ExpandCustomHostVitalsFunc = func(ctx context.Context, hostID uint, document string) (string, error) {
			return "", &fleet.MissingCustomHostVitalValueError{MissingIDs: []uint{7}, MissingNames: []string{"Asset tag"}}
		}
		cfg := []byte(`<dict><key>V</key><string>$FLEET_HOST_VITAL_7</string></dict>`)
		got, err := SubstituteFleetVarsInAppConfig(ctx, ds, cfg, host)
		require.ErrorIs(t, err, ErrUnresolvableAppConfigVar)
		require.EqualError(t, err, "Couldn't populate the custom host vital Asset tag ($FLEET_HOST_VITAL_7) because there's no value set for this host.")
		require.Nil(t, got)
	})

	t.Run("multiple variables substituted independently", func(t *testing.T) {
		cfg := []byte(`<dict><key>UUID</key><string>$FLEET_VAR_HOST_UUID</string><key>S</key><string>$FLEET_VAR_HOST_HARDWARE_SERIAL</string><key>P</key><string>$FLEET_VAR_HOST_PLATFORM</string></dict>`)
		got, err := SubstituteFleetVarsInAppConfig(ctx, emptyDS, cfg, host)
		require.NoError(t, err)
		s := string(got)
		require.Contains(t, s, "host-uuid-1")
		require.Contains(t, s, "ABC123")
		require.Contains(t, s, "<string>"+host.Platform+"</string>")
	})
}

func TestBuildInstallApplicationCommandForHost(t *testing.T) {
	host := AppConfigSubstitutionHost{HostID: 42, UUID: "host-uuid-1", Platform: "ios"}
	const (
		vitalConfiguration = `<dict><key>$FLEET_HOST_VITAL_7</key><string>v</string></dict>`
		bothConfiguration  = `<dict><key>User</key><string>$FLEET_VAR_HOST_END_USER_IDP_USERNAME</string><key>$FLEET_HOST_VITAL_7</key><string>v</string></dict>`
	)
	dbErr := errors.New("connection reset")
	missingVital := &fleet.MissingCustomHostVitalValueError{MissingIDs: []uint{7}, MissingNames: []string{"Asset tag"}}

	cases := []struct {
		name           string
		configuration  string
		idpErr         error
		vital          string
		vitalErr       error
		unresolvable   bool
		expectedErr    error
		expectedReason string
	}{
		{name: "the host has every value", configuration: bothConfiguration, vital: "ServerURL"},
		{
			name: "the host has no value", configuration: bothConfiguration, vitalErr: missingVital, unresolvable: true,
			expectedReason: missingVital.Error(),
		},
		{
			name: "the host's value makes the configuration invalid", configuration: vitalConfiguration, vital: "Command", unresolvable: true,
			expectedReason: `The app's configuration isn't valid: "Command" must be a dict`,
		},
		{name: "database error reading the IdP user", configuration: bothConfiguration, idpErr: dbErr, expectedErr: dbErr},
		{name: "database error reading the vitals", configuration: bothConfiguration, vitalErr: dbErr, expectedErr: dbErr},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.HostIDsByIdentifierFunc = func(context.Context, fleet.TeamFilter, []string) ([]uint, error) { return []uint{42}, nil }
			ds.ScimUserByHostIDFunc = func(context.Context, uint) (*fleet.HostScimUser, error) {
				if c.idpErr != nil {
					return nil, c.idpErr
				}
				return &fleet.HostScimUser{UserName: "alice@example.com"}, nil
			}
			ds.ListHostDeviceMappingFunc = func(context.Context, uint) ([]*fleet.HostDeviceMapping, error) { return nil, nil }
			ds.ExpandCustomHostVitalsFunc = func(_ context.Context, _ uint, document string) (string, error) {
				return strings.ReplaceAll(document, "$FLEET_HOST_VITAL_7", c.vital), c.vitalErr
			}

			cmd, err := BuildInstallApplicationCommandForHost(t.Context(), ds, InstallApplicationParams{
				CommandUUID:   "cmd-1",
				ITunesStoreID: "1001",
				Configuration: []byte(c.configuration),
			}, host)
			switch {
			case c.unresolvable:
				require.ErrorIs(t, err, ErrUnresolvableAppConfigVar)
				require.Equal(t, c.expectedReason, UnresolvableAppConfigFailureReason(err))
			case c.expectedErr != nil:
				require.ErrorIs(t, err, c.expectedErr)
				require.NotErrorIs(t, err, ErrUnresolvableAppConfigVar)
			default:
				require.NoError(t, err)
				require.Contains(t, string(cmd), "<string>alice@example.com</string>")
				require.Contains(t, string(cmd), "<key>ServerURL</key>")
			}
		})
	}
}

// Ensure the result of substitution slots into BuildInstallApplicationCommand
// without breaking the plist envelope.
func TestSubstituteThenBuildRoundTrip(t *testing.T) {
	ctx := context.Background()
	cfg := []byte(`<dict><key>UUID</key><string>$FLEET_VAR_HOST_UUID</string></dict>`)
	host := AppConfigSubstitutionHost{UUID: "uuid-x", Platform: "ios"}

	substituted, err := SubstituteFleetVarsInAppConfig(ctx, new(mock.Store), cfg, host)
	require.NoError(t, err)

	cmd, err := BuildInstallApplicationCommand(InstallApplicationParams{
		CommandUUID:   "cmd",
		HostPlatform:  "ios",
		ITunesStoreID: "1",
		Configuration: substituted,
	})
	require.NoError(t, err)

	var parsed map[string]any
	format, err := plist.Unmarshal(cmd, &parsed)
	require.NoError(t, err)
	require.Equal(t, plist.XMLFormat, format)
	command, _ := parsed["Command"].(map[string]any)
	configDict, ok := command["Configuration"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "uuid-x", configDict["UUID"])
}

func TestBuildInstallApplicationCommand_UserConfiguration(t *testing.T) {
	// build commands from malformed user configurations, the Configuration key should contain only
	// the values the plist parser kept
	malformedCases := []struct {
		name                  string
		userConfiguration     string
		expectedConfiguration string
	}{
		{"user configuration with two dicts inside the plist element", `<plist><dict/><dict/></plist>`, `<dict></dict>`},
		{"user configuration with text after the dict", `<dict/>trailing`, `<dict></dict>`},
		{"user configuration with two root dicts", `<dict/><dict/>`, `<dict></dict>`},
		{"user configuration with two keys in a row", `<dict><key>a</key><key>b</key><string>x</string></dict>`, `<dict><key>b</key><string>x</string></dict>`},
		{"user configuration with text inside a true element", `<dict><key>a</key><true>yes</true></dict>`, `<dict><key>a</key><true/></dict>`},
		{"user configuration with an element inside a key", `<dict><key>a<b/></key><string/></dict>`, `<dict><key>a</key><string></string></dict>`},
		{"user configuration with an element inside a string", `<dict><key>a</key><string>x<b/></string></dict>`, `<dict><key>a</key><string>x</string></dict>`},
		{"user configuration with a key and no value", `<dict><key>a</key></dict>`, `<dict></dict>`},
		{"user configuration with a nested key and no value", `<dict><key>a</key><dict><key>b</key></dict></dict>`, `<dict><key>a</key><dict></dict></dict>`},
	}
	for _, c := range malformedCases {
		t.Run(c.name, func(t *testing.T) {
			commandBytes, err := BuildInstallApplicationCommand(InstallApplicationParams{
				CommandUUID:   "uuid",
				HostPlatform:  "ios",
				ITunesStoreID: "1",
				Configuration: []byte(c.userConfiguration),
			})
			require.NoError(t, err)
			sentConfiguration := configurationXMLFromCommand(string(commandBytes))
			require.Equal(t, c.expectedConfiguration, sentConfiguration)
		})
	}

	// build commands from user configurations the plist parser can't read, the build should fail
	unparseableCases := []struct {
		name              string
		userConfiguration string
	}{
		{"user configuration with an array root", `<array/>`},
		{"user configuration with data that isn't base64", `<dict><key>a</key><data>!!!</data></dict>`},
		{"user configuration with text directly inside the dict", `<dict>blablabla</dict>`},
		{"user configuration with text before the dict", `text<dict/>`},
		{"user configuration with text after the last value in the dict", `<dict><key>a</key><string>x</string>trailing</dict>`},
		{"user configuration with text directly inside an array", `<dict><key>a</key><array>junk</array></dict>`},
		{"user configuration with an empty plist element", `<plist></plist>`},
	}
	for _, c := range unparseableCases {
		t.Run(c.name, func(t *testing.T) {
			_, err := BuildInstallApplicationCommand(InstallApplicationParams{
				CommandUUID:   "uuid",
				HostPlatform:  "ios",
				ITunesStoreID: "1",
				Configuration: []byte(c.userConfiguration),
			})
			require.Error(t, err)
		})
	}

	// build a command from a Command user configuration, the command should contain its
	// ManagementFlags, Configuration and Attributes
	commandBytes, err := BuildInstallApplicationCommand(InstallApplicationParams{
		CommandUUID:   "uuid",
		HostPlatform:  "ios",
		ITunesStoreID: "1",
		Configuration: []byte(`<dict>
	<key>Command</key>
	<dict>
		<key>ManagementFlags</key>
		<integer>0</integer>
		<key>Configuration</key>
		<dict>
			<key>ServerURL</key>
			<string>https://wiki.acme.internal</string>
		</dict>
		<key>Attributes</key>
		<dict>
			<key>VPNUUID</key>
			<string>3B7C0E5A-9D21-4F6B-8E3C-A51F02D7B6E4</string>
		</dict>
	</dict>
</dict>`),
	})
	require.NoError(t, err)
	command, err := commandDictFromInstallApplication(commandBytes)
	require.NoError(t, err)
	require.Equal(t, uint64(0), command["ManagementFlags"])
	require.Equal(t, map[string]any{"ServerURL": "https://wiki.acme.internal"}, command["Configuration"])
	require.Equal(t, map[string]any{"VPNUUID": "3B7C0E5A-9D21-4F6B-8E3C-A51F02D7B6E4"}, command["Attributes"])
	require.Equal(t, uint64(1), command["iTunesStoreID"])
	require.Equal(t, "Managed", command["ChangeManagementState"])

	// build a command from a Command user configuration with an empty dict, the command should
	// match the one built without a user configuration
	defaultCommandBytes, err := BuildInstallApplicationCommand(InstallApplicationParams{
		CommandUUID:   "uuid",
		HostPlatform:  "ios",
		ITunesStoreID: "1",
	})
	require.NoError(t, err)
	emptyCommandBytes, err := BuildInstallApplicationCommand(InstallApplicationParams{
		CommandUUID:   "uuid",
		HostPlatform:  "ios",
		ITunesStoreID: "1",
		Configuration: []byte(`<dict><key>Command</key><dict></dict></dict>`),
	})
	require.NoError(t, err)
	require.Equal(t, string(defaultCommandBytes), string(emptyCommandBytes))

	// build a command from a user configuration without a Command key, the command should contain
	// the whole user configuration as Configuration and the default ManagementFlags
	commandBytes, err = BuildInstallApplicationCommand(InstallApplicationParams{
		CommandUUID:   "uuid",
		HostPlatform:  "ios",
		ITunesStoreID: "1",
		Configuration: []byte(`<dict><key>ServerURL</key><string>https://wiki.acme.internal</string></dict>`),
	})
	require.NoError(t, err)
	command, err = commandDictFromInstallApplication(commandBytes)
	require.NoError(t, err)
	require.Equal(t, uint64(1), command["ManagementFlags"])
	require.Equal(t, map[string]any{"ServerURL": "https://wiki.acme.internal"}, command["Configuration"])
	require.NotContains(t, command, "Attributes")

	// build a command for a personal (BYOD) host from a Command user configuration, the command
	// should leave out ChangeManagementState and contain ManagementFlags and Attributes
	commandBytes, err = BuildInstallApplicationCommand(InstallApplicationParams{
		CommandUUID:      "uuid",
		HostPlatform:     "ios",
		ITunesStoreID:    "1",
		IsUserEnrollment: true,
		Configuration:    []byte(`<dict><key>Command</key><dict><key>ManagementFlags</key><integer>0</integer><key>Attributes</key><dict><key>VPNUUID</key><string>3B7C0E5A-9D21-4F6B-8E3C-A51F02D7B6E4</string></dict></dict></dict>`),
	})
	require.NoError(t, err)
	command, err = commandDictFromInstallApplication(commandBytes)
	require.NoError(t, err)
	require.NotContains(t, command, "ChangeManagementState")
	require.Equal(t, uint64(0), command["ManagementFlags"])
	require.Equal(t, map[string]any{"VPNUUID": "3B7C0E5A-9D21-4F6B-8E3C-A51F02D7B6E4"}, command["Attributes"])
}

func commandDictFromInstallApplication(commandBytes []byte) (map[string]any, error) {
	var installApplication struct {
		Command map[string]any `plist:"Command"`
	}
	_, err := plist.Unmarshal(commandBytes, &installApplication)
	if err != nil {
		return nil, err
	}
	return installApplication.Command, nil
}

func configurationXMLFromCommand(command string) string {
	start := strings.Index(command, "<key>Configuration</key>") + len("<key>Configuration</key>")
	end := strings.Index(command, "<key>RequestType</key>")
	return strings.Join(strings.Fields(command[start:end]), "")
}
