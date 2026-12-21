package mysql

import (
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

// The service computes the disk encryption flags when it validates a profile; every user write path must store them,
// and a label-only edit (no new content) must keep them.
func TestMDMDiskEncryptionFlagsWritePaths(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()

	appleFlags := func(uuid string) (fileVault, escrow bool) {
		var got struct {
			FileVault bool `db:"has_filevault_payload"`
			Escrow    bool `db:"has_fde_recovery_key_escrow_payload"`
		}
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &got, `SELECT has_filevault_payload, has_fde_recovery_key_escrow_payload
				FROM mdm_apple_configuration_profiles WHERE profile_uuid = ?`, uuid)
		})
		return got.FileVault, got.Escrow
	}
	windowsFlag := func(uuid string) (got bool) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &got, `SELECT targets_bitlocker_csp FROM mdm_windows_configuration_profiles WHERE profile_uuid = ?`, uuid)
		})
		return got
	}
	appleUUID := func(identifier string) string {
		var uuid string
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &uuid, `SELECT profile_uuid FROM mdm_apple_configuration_profiles WHERE identifier = ?`, identifier)
		})
		return uuid
	}
	windowsUUID := func(name string) string {
		var uuid string
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &uuid, `SELECT profile_uuid FROM mdm_windows_configuration_profiles WHERE name = ?`, name)
		})
		return uuid
	}

	t.Run("apple single add and edit", func(t *testing.T) {
		cp := configProfileForTest(t, "A1", "a1", "a1-uuid")
		cp.HasFileVaultPayload, cp.HasFDERecoveryKeyEscrowPayload = true, true
		created, err := ds.NewMDMAppleConfigProfile(ctx, *cp, nil)
		require.NoError(t, err)
		fv, esc := appleFlags(created.ProfileUUID)
		require.True(t, fv)
		require.True(t, esc)

		// new content without disk encryption payloads clears them
		edited := configProfileForTest(t, "A1", "a1", "a1-uuid-2")
		edited.ProfileUUID = created.ProfileUUID
		_, err = ds.UpdateMDMAppleConfigProfile(ctx, *edited, nil)
		require.NoError(t, err)
		fv, esc = appleFlags(created.ProfileUUID)
		require.False(t, fv)
		require.False(t, esc)

		// set again, then a label-only edit (no content) keeps them
		edited = configProfileForTest(t, "A1", "a1", "a1-uuid-3")
		edited.ProfileUUID = created.ProfileUUID
		edited.HasFileVaultPayload = true
		_, err = ds.UpdateMDMAppleConfigProfile(ctx, *edited, nil)
		require.NoError(t, err)
		_, err = ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
			ProfileUUID: created.ProfileUUID, Identifier: "a1", Name: "A1 renamed",
		}, nil)
		require.NoError(t, err)
		fv, esc = appleFlags(created.ProfileUUID)
		require.True(t, fv)
		require.False(t, esc)
	})

	t.Run("windows single add and edit", func(t *testing.T) {
		cp := windowsConfigProfileForTest(t, "W1", "./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption")
		cp.TargetsBitLockerCSP = true
		created, err := ds.NewMDMWindowsConfigProfile(ctx, *cp, nil)
		require.NoError(t, err)
		require.True(t, windowsFlag(created.ProfileUUID))

		edited := windowsConfigProfileForTest(t, "W1", "./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera")
		edited.ProfileUUID = created.ProfileUUID
		_, err = ds.UpdateMDMWindowsConfigProfile(ctx, *edited, nil)
		require.NoError(t, err)
		require.False(t, windowsFlag(created.ProfileUUID))

		edited = windowsConfigProfileForTest(t, "W1", "./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption")
		edited.ProfileUUID = created.ProfileUUID
		edited.TargetsBitLockerCSP = true
		_, err = ds.UpdateMDMWindowsConfigProfile(ctx, *edited, nil)
		require.NoError(t, err)
		_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{ProfileUUID: created.ProfileUUID, Name: "W1 renamed"}, nil)
		require.NoError(t, err)
		require.True(t, windowsFlag(created.ProfileUUID))
	})

	t.Run("batch", func(t *testing.T) {
		team, err := ds.NewTeam(ctx, &fleet.Team{Name: "disk encryption flags"})
		require.NoError(t, err)

		apple := configProfileForTest(t, "BA", "ba", "ba-uuid")
		apple.HasFileVaultPayload, apple.HasFDERecoveryKeyEscrowPayload = true, true
		win := windowsConfigProfileForTest(t, "BW", "./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption")
		win.TargetsBitLockerCSP = true
		_, err = ds.BatchSetMDMProfiles(ctx, &team.ID, []*fleet.MDMAppleConfigProfile{apple}, []*fleet.MDMWindowsConfigProfile{win}, nil, nil, nil)
		require.NoError(t, err)
		fv, esc := appleFlags(appleUUID("ba"))
		require.True(t, fv)
		require.True(t, esc)
		require.True(t, windowsFlag(windowsUUID("BW")))

		// the upsert updates the flags with the new content
		apple = configProfileForTest(t, "BA", "ba", "ba-uuid-2")
		win = windowsConfigProfileForTest(t, "BW", "./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera")
		_, err = ds.BatchSetMDMProfiles(ctx, &team.ID, []*fleet.MDMAppleConfigProfile{apple}, []*fleet.MDMWindowsConfigProfile{win}, nil, nil, nil)
		require.NoError(t, err)
		fv, esc = appleFlags(appleUUID("ba"))
		require.False(t, fv)
		require.False(t, esc)
		require.False(t, windowsFlag(windowsUUID("BW")))
	})
}

func TestGetCustomDiskEncryptionProfiles(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "custom disk encryption profiles"})
	require.NoError(t, err)

	get := func(teamID uint) *fleet.CustomDiskEncryptionProfiles {
		got, err := ds.GetCustomDiskEncryptionProfiles(ctx, teamID)
		require.NoError(t, err)
		return got
	}
	require.Equal(t, &fleet.CustomDiskEncryptionProfiles{}, get(0))

	// unflagged profiles don't count
	_, err = ds.NewMDMAppleConfigProfile(ctx, *configProfileForTest(t, "plain", "plain", "plain-uuid"), nil)
	require.NoError(t, err)
	_, err = ds.NewMDMWindowsConfigProfile(ctx, *windowsConfigProfileForTest(t, "plain-win", "./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera"), nil)
	require.NoError(t, err)
	require.Equal(t, &fleet.CustomDiskEncryptionProfiles{}, get(0))

	fv := configProfileForTest(t, "fv", "fv", "fv-uuid")
	fv.HasFileVaultPayload = true
	_, err = ds.NewMDMAppleConfigProfile(ctx, *fv, nil)
	require.NoError(t, err)
	got := get(0)
	require.True(t, got.AppleFileVault)
	require.False(t, got.AppleEscrow)

	esc := configProfileForTest(t, "esc", "esc", "esc-uuid")
	esc.TeamID = &team.ID
	esc.HasFileVaultPayload, esc.HasFDERecoveryKeyEscrowPayload = true, true
	_, err = ds.NewMDMAppleConfigProfile(ctx, *esc, nil)
	require.NoError(t, err)
	win := windowsConfigProfileForTest(t, "bl", "./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption")
	win.TeamID = &team.ID
	win.TargetsBitLockerCSP = true
	_, err = ds.NewMDMWindowsConfigProfile(ctx, *win, nil)
	require.NoError(t, err)

	got = get(team.ID)
	require.True(t, got.AppleFileVault)
	require.True(t, got.AppleEscrow)
	require.Len(t, got.WindowsBitLocker, 1)
	require.Contains(t, string(got.WindowsBitLocker[0]), "BitLocker/RequireDeviceEncryption")
	// fleets are separate
	require.Empty(t, get(0).WindowsBitLocker)

	// stored content is returned unexpanded; the caller expands secrets
	secret := windowsConfigProfileForTest(t, "bl-secret", "$FLEET_SECRET_X")
	secret.TeamID = &team.ID
	secret.TargetsBitLockerCSP = true
	_, err = ds.NewMDMWindowsConfigProfile(ctx, *secret, nil)
	require.NoError(t, err)
	got = get(team.ID)
	require.Len(t, got.WindowsBitLocker, 2)
	require.Contains(t, string(got.WindowsBitLocker[0])+string(got.WindowsBitLocker[1]), "$FLEET_SECRET_X")
}
