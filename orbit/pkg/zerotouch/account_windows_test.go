//go:build windows

//nolint:gosec // G103: unsafe required for Windows API calls.
package zerotouch

import (
	"errors"
	"os"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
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
	password, err := newRandomPassword()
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
	require.False(t, hiddenFromSignInScreen(t, SetupAccountName), "an account fleetd didn't create stays on the sign-in screen")

	require.NoError(t, deleteOwnAccount(SetupAccountName, SetupAccountDescription))
	exists, err = localAccountExists(SetupAccountName)
	require.NoError(t, err)
	require.True(t, exists, "an account fleetd didn't create is left alone")
}

func TestSetupAccountHiddenFromSignInScreen(t *testing.T) {
	if os.Getenv("CI") == "" {
		t.Skip("creates a local account: runs on CI only")
	}
	exists, err := localAccountExists(SetupAccountName)
	require.NoError(t, err)
	if exists {
		t.Skipf("%s already exists on this machine", SetupAccountName)
	}
	password, err := newRandomPassword()
	require.NoError(t, err)
	info := userInfo1{
		name: utf16Ptr(SetupAccountName), password: utf16Ptr(password), priv: userPrivUser,
		comment: utf16Ptr(SetupAccountDescription), flags: ufScript,
	}
	r, _, _ := procNetUserAdd.Call(0, 1, uintptr(unsafe.Pointer(&info)), 0)
	require.Equal(t, uintptr(nerrSuccess), r)
	t.Cleanup(func() { require.NoError(t, deleteOwnAccount(SetupAccountName, SetupAccountDescription)) })
	require.False(t, hiddenFromSignInScreen(t, SetupAccountName))

	changed, err := changeSetupAccountPassword()
	require.NoError(t, err)
	require.True(t, changed)
	require.True(t, hiddenFromSignInScreen(t, SetupAccountName))

	require.NoError(t, deleteOwnAccount(SetupAccountName, SetupAccountDescription))
	require.False(t, hiddenFromSignInScreen(t, SetupAccountName), "the entry goes with the account")
}

func hiddenFromSignInScreen(t *testing.T, name string) bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, specialAccountsKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false
	}
	require.NoError(t, err)
	defer k.Close()
	v, _, err := k.GetIntegerValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return false
	}
	require.NoError(t, err)
	return v == 0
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
	password, err := newRandomPassword()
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
