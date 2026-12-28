//go:build windows

//nolint:gosec // G103: unsafe required for Windows API calls.
package zerotouch

import (
	"os"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/fleetdm/fleet/v4/orbit/pkg/zerotouch/unattend"
)

// It creates and deletes a real local account, so it runs only on CI, which runs it as an administrator.
func TestSetupAccountWithAnotherDescription(t *testing.T) {
	if os.Getenv("CI") == "" {
		t.Skip("creates a local account: runs on CI only")
	}
	exists, err := localAccountExists(SetupAccountName)
	require.NoError(t, err)
	if exists {
		t.Skipf("%s already exists on this machine", SetupAccountName)
	}
	password, err := unattend.NewPassword()
	require.NoError(t, err)
	info := userInfo1{
		name: utf16Ptr(SetupAccountName), password: utf16Ptr(password), priv: userPrivUser,
		comment: utf16Ptr("Another app"), flags: ufScript,
	}
	r, _, _ := procNetUserAdd.Call(0, 1, uintptr(unsafe.Pointer(&info)), 0)
	require.Equal(t, uintptr(nerrSuccess), r)
	t.Cleanup(func() { _, _, _ = procNetUserDel.Call(0, uintptr(unsafe.Pointer(utf16Ptr(SetupAccountName)))) })

	changed, err := changeSetupAccountPassword()
	require.NoError(t, err)
	require.False(t, changed, "the password of an account fleetd didn't create stays")

	require.NoError(t, deleteOwnAccount(SetupAccountName, SetupAccountDescription))
	exists, err = localAccountExists(SetupAccountName)
	require.NoError(t, err)
	require.True(t, exists, "an account fleetd didn't create is left alone")
}

// A standard user holds no batch logon right, like an administrator on an image that took the right from Administrators.
func TestLogonSetupAccountWithoutBatchLogonRight(t *testing.T) {
	if os.Getenv("CI") == "" {
		t.Skip("creates a local account: runs on CI only")
	}
	exists, err := localAccountExists(SetupAccountName)
	require.NoError(t, err)
	if exists {
		t.Skipf("%s already exists on this machine", SetupAccountName)
	}
	password, err := unattend.NewPassword()
	require.NoError(t, err)
	info := userInfo1{
		name: utf16Ptr(SetupAccountName), password: utf16Ptr(password), priv: userPrivUser,
		comment: utf16Ptr(SetupAccountDescription), flags: ufScript,
	}
	r, _, _ := procNetUserAdd.Call(0, 1, uintptr(unsafe.Pointer(&info)), 0)
	require.Equal(t, uintptr(nerrSuccess), r)
	t.Cleanup(func() { _, _, _ = procNetUserDel.Call(0, uintptr(unsafe.Pointer(utf16Ptr(SetupAccountName)))) })

	_, err = logonAsBatchJob(SetupAccountName, password)
	require.ErrorIs(t, err, windows.ERROR_LOGON_TYPE_NOT_GRANTED)

	token, err := logonSetupAccountAsBatchJob(password)
	require.NoError(t, err)
	require.NoError(t, token.Close())

	_, err = logonAsBatchJob(SetupAccountName, password)
	require.ErrorIs(t, err, windows.ERROR_LOGON_TYPE_NOT_GRANTED, "the account holds the right only for the logon")
}
