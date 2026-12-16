package tables

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"fmt"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/stretchr/testify/require"
)

func TestUp_20261215092639(t *testing.T) {
	db := applyUpToPrev(t)

	const key = "0123456789abcdef0123456789abcdef"
	SetServerPrivateKey(key)
	t.Cleanup(func() { SetServerPrivateKey("") })
	// Same format as the datastore's encrypt: AES-GCM nonce||ciphertext.
	addSecret := func(name, value string) {
		block, err := aes.NewCipher([]byte(key))
		require.NoError(t, err)
		gcm, err := cipher.NewGCM(block)
		require.NoError(t, err)
		nonce := make([]byte, gcm.NonceSize())
		_, err = rand.Read(nonce)
		require.NoError(t, err)
		execNoErr(t, db, `INSERT INTO secret_variables (name, value) VALUES (?, ?)`, name, gcm.Seal(nonce, nonce, []byte(value), nil))
	}
	addSecret("FV_TYPE", mobileconfig.FleetFileVaultPayloadType)
	addSecret("BL_NODE", "./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption")
	// Whole-profile secrets: the datastore substitutes these unescaped, since the document doesn't start with markup.
	addSecret("BL_PROFILE", `<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption</LocURI></Target></Item></Replace>`)
	addSecret("CAMERA_PROFILE", `<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera</LocURI></Target></Item></Replace>`)
	// Unreadable secrets, one unused and one used: neither may block the upgrade.
	execNoErr(t, db, `INSERT INTO secret_variables (name, value) VALUES ('UNUSED_BROKEN', 'not encrypted'), ('USED_BROKEN', 'not encrypted')`)

	prev := profileBatchSize20261215092639
	profileBatchSize20261215092639 = 2 // exercise the batching
	t.Cleanup(func() { profileBatchSize20261215092639 = prev })

	apple := func(payloadType, extra string) string {
		return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
	<key>PayloadContent</key><array><dict>
		<key>PayloadType</key><string>%s</string>%s
		<key>PayloadIdentifier</key><string>com.example.p</string>
		<key>PayloadUUID</key><string>00000000-0000-0000-0000-000000000001</string>
		<key>PayloadVersion</key><integer>1</integer>
	</dict></array>
	<key>PayloadDisplayName</key><string>Example</string>
	<key>PayloadIdentifier</key><string>com.example</string>
	<key>PayloadType</key><string>Configuration</string>
	<key>PayloadUUID</key><string>00000000-0000-0000-0000-000000000002</string>
	<key>PayloadVersion</key><integer>1</integer>
</dict></plist>`, payloadType, extra)
	}
	addSecret("FV_PROFILE", apple(mobileconfig.FleetFileVaultPayloadType, ""))
	windows := func(locURI string) string {
		return fmt.Sprintf(`<Replace><Item><Target><LocURI>%s</LocURI></Target><Data>1</Data></Item></Replace>`, locURI)
	}

	uploadedAt := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	appleRows := []struct {
		uuid, name, content       string
		wantFileVault, wantEscrow bool
	}{
		{"a-fv", "FileVault", apple(mobileconfig.FleetFileVaultPayloadType, ""), true, false},
		{"a-escrow", "Escrow", apple(mobileconfig.FleetRecoveryKeyEscrowPayloadType, ""), true, true},
		{"a-mcx", "MCX", apple(mobileconfig.FleetCustomSettingsPayloadType, "<key>dontAllowFDEEnable</key><true/>"), true, false},
		{"a-mcx-disable", "MCX disable only", apple(mobileconfig.FleetCustomSettingsPayloadType, "<key>dontAllowFDEDisable</key><true/>"), false, false},
		{"a-other", "Other", apple("com.apple.security.scep", ""), false, false},
		{"a-fleet", mdm.FleetFileVaultProfileName, apple(mobileconfig.FleetFileVaultPayloadType, ""), false, false},
		{"a-garbage", "Garbage", "not a plist", false, false},
		{"a-secret", "Secret", apple("$FLEET_SECRET_FV_TYPE", ""), true, false},
		{"a-missing-secret", "Missing secret", apple("${FLEET_SECRET_NOPE}", ""), false, false},
		{"a-whole-secret", "Whole-profile secret", "$FLEET_SECRET_FV_PROFILE", true, false},
	}
	for i, r := range appleRows {
		execNoErr(t, db, `INSERT INTO mdm_apple_configuration_profiles (profile_uuid, identifier, name, mobileconfig, checksum, uploaded_at)
			VALUES (?, ?, ?, ?, UNHEX(MD5(?)), ?)`, r.uuid, fmt.Sprintf("i%d", i), r.name, r.content, r.content, uploadedAt)
	}

	winRows := []struct {
		uuid, name, content string
		want                bool
	}{
		{"w-bitlocker", "BitLocker", windows("./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption"), true},
		{"w-allowlisted", "Allowlisted", windows("./Device/Vendor/MSFT/BitLocker/FixedDrivesRequireEncryption"), true},
		{"w-other", "Other", windows("./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera"), false},
		{"w-second-item", "Second item", `<Replace>
			<Item><Target><LocURI>./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera</LocURI></Target><Data>1</Data></Item>
			<Item><Target><LocURI>./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption</LocURI></Target><Data>1</Data></Item>
		</Replace>`, true},
		{"w-cdata", "CDATA", windows("./Device/Vendor/MSFT/Bit<![CDATA[Locker]]>/RequireDeviceEncryption"), true},
		{"w-secret", "Secret", windows("$FLEET_SECRET_BL_NODE"), true},
		{"w-broken-secret", "Broken secret", windows("$FLEET_SECRET_USED_BROKEN"), false},
		{"w-whole-secret", "Whole-profile secret", "${FLEET_SECRET_BL_PROFILE}", true},
		{"w-whole-secret-other", "Whole-profile secret, other CSP", " $FLEET_SECRET_CAMERA_PROFILE\n", false},
		{"w-data-locuri", "LocURI in Data", `<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera</LocURI></Target><Data><LocURI>./Device/Vendor/MSFT/BitLocker/X</LocURI></Data></Item></Replace>`, false},
		{"w-fleet", mdm.FleetWindowsOSUpdatesProfileName, windows("./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption"), false},
	}
	for _, r := range winRows {
		execNoErr(t, db, `INSERT INTO mdm_windows_configuration_profiles (profile_uuid, name, syncml, uploaded_at) VALUES (?, ?, ?, ?)`,
			r.uuid, r.name, r.content, uploadedAt)
	}

	type checksums struct {
		UUID       string    `db:"profile_uuid"`
		Checksum   []byte    `db:"checksum"`
		UploadedAt time.Time `db:"uploaded_at"`
	}
	var appleBefore, winBefore []checksums
	require.NoError(t, db.Select(&appleBefore, `SELECT profile_uuid, checksum, uploaded_at FROM mdm_apple_configuration_profiles ORDER BY profile_uuid`))
	require.NoError(t, db.Select(&winBefore, `SELECT profile_uuid, checksum, uploaded_at FROM mdm_windows_configuration_profiles ORDER BY profile_uuid`))

	applyNext(t, db)

	for _, r := range appleRows {
		var got struct {
			FileVault bool `db:"has_filevault_payload"`
			Escrow    bool `db:"has_fde_recovery_key_escrow_payload"`
		}
		require.NoError(t, db.Get(&got, `SELECT has_filevault_payload, has_fde_recovery_key_escrow_payload
			FROM mdm_apple_configuration_profiles WHERE profile_uuid = ?`, r.uuid))
		require.Equal(t, r.wantFileVault, got.FileVault, r.name)
		require.Equal(t, r.wantEscrow, got.Escrow, r.name)
	}
	for _, r := range winRows {
		var got bool
		require.NoError(t, db.Get(&got, `SELECT targets_bitlocker_csp FROM mdm_windows_configuration_profiles WHERE profile_uuid = ?`, r.uuid))
		require.Equal(t, r.want, got, r.name)
	}

	var appleAfter, winAfter []checksums
	require.NoError(t, db.Select(&appleAfter, `SELECT profile_uuid, checksum, uploaded_at FROM mdm_apple_configuration_profiles ORDER BY profile_uuid`))
	require.NoError(t, db.Select(&winAfter, `SELECT profile_uuid, checksum, uploaded_at FROM mdm_windows_configuration_profiles ORDER BY profile_uuid`))
	require.Equal(t, appleBefore, appleAfter)
	require.Equal(t, winBefore, winAfter)
}
