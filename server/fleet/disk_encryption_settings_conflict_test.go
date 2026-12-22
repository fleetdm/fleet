package fleet_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/stretchr/testify/require"
)

func TestDiskEncryptionSettingsConflict(t *testing.T) {
	const (
		macOSField   = "mdm.apple_settings.enable_disk_encryption"
		escrowField  = "mdm.apple_settings.enable_escrow_disk_encryption_key"
		windowsField = "mdm.windows_settings.enable_disk_encryption"
	)
	blocked := []byte(`<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/BitLocker/SystemDrivesRequireStartupAuthentication</LocURI></Target></Item></Replace>`)
	allowed := []byte(`<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/BitLocker/FixedDrivesRequireEncryption</LocURI></Target></Item></Replace>`)
	secret := []byte(`<Replace><Item><Target><LocURI>$FLEET_SECRET_BL</LocURI></Target></Item></Replace>`)

	off := fleet.DiskEncryptionConfig{}
	macOS := fleet.DiskEncryptionConfig{MacOSEnabled: true, MacOSEscrowEnabled: true}
	escrowOnly := fleet.DiskEncryptionConfig{MacOSEscrowEnabled: true}
	windows := fleet.DiskEncryptionConfig{WindowsEnabled: true}

	fileVault := &fleet.CustomDiskEncryptionProfiles{AppleFileVault: true}
	escrow := &fleet.CustomDiskEncryptionProfiles{AppleFileVault: true, AppleEscrow: true}

	type testCase struct {
		name      string
		old, cfg  fleet.DiskEncryptionConfig
		profiles  *fleet.CustomDiskEncryptionProfiles
		secrets   map[string]string
		wantField string
		wantMsg   string // defaults to the conflict message when wantField is set
		noLookup  bool
	}
	cases := []testCase{
		{name: "nothing turns on", old: macOS, cfg: macOS, profiles: escrow, noLookup: true},
		{name: "PIN only", old: windows, cfg: fleet.DiskEncryptionConfig{WindowsEnabled: true, BitLockerPINRequired: true}, noLookup: true},
		{name: "Linux escrow only", cfg: fleet.DiskEncryptionConfig{LinuxEscrowEnabled: true}, noLookup: true},
		{name: "enforcement off, escrow stays on", old: macOS, cfg: escrowOnly, profiles: escrow, noLookup: true},
		{name: "macOS on, FileVault profile", cfg: macOS, profiles: fileVault, wantField: macOSField},
		{name: "macOS on, no profile", cfg: macOS, profiles: &fleet.CustomDiskEncryptionProfiles{}},
		{name: "escrow only on, escrow profile", cfg: escrowOnly, profiles: escrow, wantField: escrowField},
		{name: "escrow only on, FileVault-only profile", cfg: escrowOnly, profiles: fileVault},
		{name: "escrow on with enforcement already on", old: fleet.DiskEncryptionConfig{MacOSEnabled: true}, cfg: macOS, profiles: escrow, noLookup: true},
		{name: "enforcement off while escrow turns on", old: fleet.DiskEncryptionConfig{MacOSEnabled: true}, cfg: escrowOnly, profiles: escrow, wantField: escrowField},
		{name: "Windows on, allowlisted only", cfg: windows, profiles: &fleet.CustomDiskEncryptionProfiles{WindowsBitLocker: [][]byte{allowed}}},
		{name: "Windows on, blocked setting", cfg: windows, profiles: &fleet.CustomDiskEncryptionProfiles{WindowsBitLocker: [][]byte{allowed, blocked}}, wantField: windowsField},
		{name: "Windows on, Apple profiles don't count", cfg: windows, profiles: escrow},
		{name: "macOS on, Windows profiles don't count", cfg: macOS, profiles: &fleet.CustomDiskEncryptionProfiles{WindowsBitLocker: [][]byte{blocked}}},
		{
			name: "Windows on, blocked setting from a secret", cfg: windows, wantField: windowsField,
			profiles: &fleet.CustomDiskEncryptionProfiles{WindowsBitLocker: [][]byte{secret}},
			secrets:  map[string]string{"BL": "./Device/Vendor/MSFT/BitLocker/SystemDrivesRequireStartupAuthentication"},
		},
		{
			name: "Windows on, missing secret", cfg: windows, wantField: windowsField,
			profiles: &fleet.CustomDiskEncryptionProfiles{WindowsBitLocker: [][]byte{secret}},
			wantMsg:  fleet.MissingSecretsError{MissingSecrets: []string{"BL"}}.Error(),
		},
		{name: "flat toggle turns on every platform", cfg: fleet.DiskEncryptionConfig{MacOSEnabled: true, MacOSEscrowEnabled: true, WindowsEnabled: true, LinuxEscrowEnabled: true}, profiles: &fleet.CustomDiskEncryptionProfiles{WindowsBitLocker: [][]byte{blocked}}, wantField: windowsField},
		{name: "new fleet, all off", old: off, cfg: off, noLookup: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.GetCustomDiskEncryptionProfilesFunc = func(ctx context.Context, teamID uint) (*fleet.CustomDiskEncryptionProfiles, error) {
				require.EqualValues(t, 7, teamID)
				return tc.profiles, nil
			}
			ds.ExpandEmbeddedSecretsFunc = func(ctx context.Context, document string) (string, error) {
				if !strings.Contains(document, "$FLEET_SECRET_BL") {
					return document, nil
				}
				v, ok := tc.secrets["BL"]
				if !ok {
					return "", fleet.MissingSecretsError{MissingSecrets: []string{"BL"}}
				}
				return strings.ReplaceAll(document, "$FLEET_SECRET_BL", v), nil
			}
			field, msg, err := fleet.DiskEncryptionSettingsConflict(t.Context(), ds, 7, tc.old, tc.cfg)
			require.NoError(t, err)
			require.Equal(t, tc.wantField, field)
			wantMsg := tc.wantMsg
			if wantMsg == "" && tc.wantField != "" {
				wantMsg = fleet.DiskEncryptionProfileExistsErrorMessage
			}
			require.Equal(t, wantMsg, msg)
			require.Equal(t, !tc.noLookup, ds.GetCustomDiskEncryptionProfilesFuncInvoked)
		})
	}

	t.Run("lookup errors are returned", func(t *testing.T) {
		ds := new(mock.Store)
		ds.GetCustomDiskEncryptionProfilesFunc = func(ctx context.Context, teamID uint) (*fleet.CustomDiskEncryptionProfiles, error) {
			return nil, errors.New("boom")
		}
		_, _, err := fleet.DiskEncryptionSettingsConflict(t.Context(), ds, 0, off, macOS)
		require.ErrorContains(t, err, "boom")
	})
}
