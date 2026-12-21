package mobileconfig

import (
	"fmt"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContainsFDEVileVaultOptionsPayload(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		contains bool
	}{
		{
			name:     "no-op",
			in:       "",
			contains: false,
		},
		{
			name: "not com.apple.MCX payload",
			in: getFileVaultOptionsPayload(FDEFileVaultOptionsPayload{
				PayloadType: "com.apple.security.scep",
			}),
			contains: false,
		},
		{
			name: "com.apple.MCX payload, no FDE options",
			in: getFileVaultOptionsPayload(FDEFileVaultOptionsPayload{
				PayloadType: FleetCustomSettingsPayloadType,
			}),
			contains: false,
		},
		{
			// Fleet Free keeps accepting it; only DiskEncryptionPayloads counts it.
			name: "com.apple.MCX payload with dontAllowFDEEnable option",
			in: getFileVaultOptionsPayload(FDEFileVaultOptionsPayload{
				PayloadType:        FleetCustomSettingsPayloadType,
				DontAllowFDEEnable: new(false),
			}),
			contains: false,
		},
		{
			name: "com.apple.MCX payload with DestroyFVKeyOnStandby option",
			in: getFileVaultOptionsPayload(FDEFileVaultOptionsPayload{
				PayloadType:           FleetCustomSettingsPayloadType,
				DestroyFVKeyOnStandby: ptr.Bool(true),
			}),
			contains: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := ContainsFDEFileVaultOptionsPayload([]byte(tc.in))
			require.NoError(t, err)
			assert.Equal(t, tc.contains, result)
		})
	}
}

func getFileVaultOptionsPayload(payload FDEFileVaultOptionsPayload) string {
	var DestroyFVKeyOnStandby, dontAllowFDEEnable string

	if payload.DestroyFVKeyOnStandby != nil {
		DestroyFVKeyOnStandby = fmt.Sprintf("<key>DestroyFVKeyOnStandby</key><%t/>", *payload.DestroyFVKeyOnStandby)
	}
	if payload.DontAllowFDEEnable != nil {
		dontAllowFDEEnable = fmt.Sprintf("<key>dontAllowFDEEnable</key><%t/>", *payload.DontAllowFDEEnable)
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>PayloadContent</key>
    <array>
        <dict>
            %s
            <key>PayloadIdentifier</key>
            <string>com.example.fdefvoptionspayload</string>
            <key>PayloadType</key>
            <string>%s</string>
            <key>PayloadUUID</key>
            <string>0a8f4102-0fbf-4d8c-b1e1-3d916f89d927</string>
            <key>PayloadVersion</key>
            <integer>1</integer>
            <key>dontAllowFDEDisable</key>
            <true/>
            %s
        </dict>
        <dict>
            <key>dontAllowFDEDisable</key>
            <true/>
            <key>PayloadIdentifier</key>
            <string>com.example.pkcs12</string>
            <key>PayloadType</key>
            <string>com.apple.security.pkcs12</string>
            <key>PayloadContent</key>
            <data>bozo</data>
            <key>PayloadUUID</key>
            <string>0a8f4102-0fbf-4d8c-b1e1-3d916f89d927</string>
            <key>PayloadVersion</key>
            <integer>1</integer>
        </dict>
    </array>
    <key>PayloadDisplayName</key>
    <string>FileVault 2 Options</string>
    <key>PayloadIdentifier</key>
    <string>com.example.myprofile</string>
    <key>PayloadType</key>
    <string>Configuration</string>
    <key>PayloadUUID</key>
    <string>92821df0-7c04-4366-b805-eb51ed87541b</string>
    <key>PayloadVersion</key>
    <integer>1</integer>
</dict>
</plist>`, DestroyFVKeyOnStandby, payload.PayloadType, dontAllowFDEEnable)
}

func TestDiskEncryptionPayloads(t *testing.T) {
	cases := []struct {
		name           string
		payload        FDEFileVaultOptionsPayload
		diskEncryption bool
		escrow         bool
		freeRejects    bool
	}{
		{name: "FileVault2", payload: FDEFileVaultOptionsPayload{PayloadType: FleetFileVaultPayloadType}, diskEncryption: true, freeRejects: true},
		{name: "escrow", payload: FDEFileVaultOptionsPayload{PayloadType: FleetRecoveryKeyEscrowPayloadType}, diskEncryption: true, escrow: true, freeRejects: true},
		{name: "MCX with dontAllowFDEEnable", payload: FDEFileVaultOptionsPayload{PayloadType: FleetCustomSettingsPayloadType, DontAllowFDEEnable: new(true)}, diskEncryption: true},
		{name: "MCX with DestroyFVKeyOnStandby", payload: FDEFileVaultOptionsPayload{PayloadType: FleetCustomSettingsPayloadType, DestroyFVKeyOnStandby: new(false)}, diskEncryption: true, freeRejects: true},
		{name: "MCX with only dontAllowFDEDisable", payload: FDEFileVaultOptionsPayload{PayloadType: FleetCustomSettingsPayloadType}},
		{name: "unrelated payload", payload: FDEFileVaultOptionsPayload{PayloadType: "com.apple.security.scep"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mc := Mobileconfig(getFileVaultOptionsPayload(tc.payload))
			diskEncryption, escrow, err := mc.DiskEncryptionPayloads()
			require.NoError(t, err)
			assert.Equal(t, tc.diskEncryption, diskEncryption)
			assert.Equal(t, tc.escrow, escrow)

			// Free rejects a subset of what the conflict checks count: it still accepts dontAllowFDEEnable.
			if tc.freeRejects {
				require.ErrorIs(t, mc.ScreenPayloads(false), ErrDiskEncryptionPayload)
			} else {
				require.NotErrorIs(t, mc.ScreenPayloads(false), ErrDiskEncryptionPayload)
			}
			require.NotErrorIs(t, mc.ScreenPayloads(true), ErrDiskEncryptionPayload)
		})
	}

	_, _, err := Mobileconfig("").DiskEncryptionPayloads()
	require.Error(t, err)
}

// A certificate data variable in another payload's <data> isn't valid base64 until it's expanded, so it must not stop the
// FileVault options from being read.
func TestDiskEncryptionPayloadsWithCertificateDataVariable(t *testing.T) {
	for _, variable := range []string{"$FLEET_VAR_DIGICERT_DATA_myCA", "${FLEET_VAR_EJBCA_DATA_myCA}"} {
		t.Run(variable, func(t *testing.T) {
			profile := getFileVaultOptionsPayload(FDEFileVaultOptionsPayload{PayloadType: FleetCustomSettingsPayloadType, DontAllowFDEEnable: new(true)})
			require.Contains(t, profile, "<data>bozo</data>")
			mc := Mobileconfig(strings.Replace(profile, "<data>bozo</data>", "<data>"+variable+"</data>", 1))

			diskEncryption, _, err := mc.DiskEncryptionPayloads()
			require.NoError(t, err)
			require.True(t, diskEncryption)
			require.NoError(t, mc.ScreenPayloads(false)) // Free still accepts dontAllowFDEEnable
		})
	}
}

// The FileVault options are only read from com.apple.MCX payloads: another payload type using the same keys with other
// value types must neither be counted nor fail parsing, whether or not the profile also has an MCX payload.
func TestFileVaultOptionsOnlyReadFromMCXPayloads(t *testing.T) {
	payload := func(payloadType, uuid, keys string) string {
		return fmt.Sprintf(`<dict>
			<key>PayloadIdentifier</key><string>com.example.%[2]s</string>
			<key>PayloadType</key><string>%[1]s</string>
			<key>PayloadUUID</key><string>%[2]s</string>
			<key>PayloadVersion</key><integer>1</integer>
			%[3]s
		</dict>`, payloadType, uuid, keys)
	}
	profile := func(payloads ...string) Mobileconfig {
		return Mobileconfig(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key><array>%s</array>
	<key>PayloadIdentifier</key><string>com.example.profile</string>
	<key>PayloadType</key><string>Configuration</string>
	<key>PayloadUUID</key><string>92821df0-7c04-4366-b805-eb51ed87541b</string>
	<key>PayloadVersion</key><integer>1</integer>
</dict>
</plist>`, strings.Join(payloads, "")))
	}
	const otherType = "com.example.settings"
	stringOptions := `<key>dontAllowFDEEnable</key><string>true</string><key>DestroyFVKeyOnStandby</key><string>true</string>`
	other := payload(otherType, "11111111-1111-1111-1111-111111111111", stringOptions)

	cases := []struct {
		name           string
		mc             Mobileconfig
		diskEncryption bool
	}{
		{"only a non-MCX payload", profile(other), false},
		{"non-MCX payload next to an MCX payload without options", profile(
			payload(FleetCustomSettingsPayloadType, "22222222-2222-2222-2222-222222222222", ""), other), false},
		{"non-MCX payload next to an MCX payload with dontAllowFDEEnable", profile(
			payload(FleetCustomSettingsPayloadType, "22222222-2222-2222-2222-222222222222", `<key>dontAllowFDEEnable</key><true/>`), other), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diskEncryption, escrow, err := tc.mc.DiskEncryptionPayloads()
			require.NoError(t, err)
			assert.Equal(t, tc.diskEncryption, diskEncryption)
			assert.False(t, escrow)

			destroyFVKey, err := ContainsFDEFileVaultOptionsPayload(tc.mc)
			require.NoError(t, err)
			assert.False(t, destroyFVKey)

			require.NoError(t, tc.mc.ScreenPayloads(false))
			require.NoError(t, tc.mc.ScreenPayloads(true))
		})
	}

	t.Run("non-boolean value in an MCX payload is a parse error", func(t *testing.T) {
		mc := profile(payload(FleetCustomSettingsPayloadType, "22222222-2222-2222-2222-222222222222", stringOptions))
		_, _, err := mc.DiskEncryptionPayloads()
		require.Error(t, err)
		require.Error(t, mc.ScreenPayloads(false))
	})
}
