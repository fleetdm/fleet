//go:build windows

//nolint:gosec // G103: unsafe required for Windows API calls.
package zerotouch

import (
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"
	"unsafe"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/fleetdm/fleet/v4/orbit/pkg/zerotouch/unattend"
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
	require.False(t, hiddenFromSignInScreen(t, SetupAccountName), "an account fleetd didn't create stays on the sign-in screen")

	require.NoError(t, deleteOwnAccount(SetupAccountName, SetupAccountDescription))
	exists, err = localAccountExists(SetupAccountName)
	require.NoError(t, err)
	require.True(t, exists, "an account fleetd didn't create is left alone")
	exists, err = (&WindowsSystem{}).SetupAccountExists()
	require.NoError(t, err)
	require.False(t, exists, "it isn't the account from unattend.xml")
}

// A power loss after the account's deletion can bring back the account and its profile's entry, but not the profile's folder.
func TestDeleteViewAccountWithoutProfileFolder(t *testing.T) {
	if os.Getenv("CI") == "" {
		t.Skip("creates a local account: runs on CI only")
	}
	exists, err := localAccountExists(ViewAccountName)
	require.NoError(t, err)
	if exists {
		t.Skipf("%s already exists on this machine", ViewAccountName)
	}
	t.Cleanup(func() { require.NoError(t, deleteViewAccount()) })
	require.NoError(t, prepareViewAccount())
	exists, err = (&WindowsSystem{}).ViewAccountExists()
	require.NoError(t, err)
	require.True(t, exists)

	sid, _, _, err := windows.LookupSID("", ViewAccountName)
	require.NoError(t, err)
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, profileListKeyPrefix+sid.String(), registry.QUERY_VALUE)
	require.NoError(t, err)
	folder, _, err := k.GetStringValue("ProfileImagePath")
	require.NoError(t, errors.Join(err, k.Close()))
	require.DirExists(t, folder)
	require.Eventually(t, func() bool {
		_ = exec.Command("cmd", "/c", "rd", "/s", "/q", folder).Run()
		_, err := os.Stat(folder)
		return os.IsNotExist(err)
	}, 30*time.Second, time.Second, "Windows can keep the profile busy for a moment")

	require.NoError(t, deleteViewAccount())
	exists, err = (&WindowsSystem{}).ViewAccountExists()
	require.NoError(t, err)
	require.False(t, exists)
	_, err = registry.OpenKey(registry.LOCAL_MACHINE, profileListKeyPrefix+sid.String(), registry.QUERY_VALUE)
	require.ErrorIs(t, err, registry.ErrNotExist)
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
	password, err := unattend.NewPassword()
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

// Windows refuses password policies from MDM while a standard user can't change their password.
func TestViewAccountCanChangePassword(t *testing.T) {
	if os.Getenv("CI") == "" {
		t.Skip("creates a local account: runs on CI only")
	}
	exists, err := localAccountExists(ViewAccountName)
	require.NoError(t, err)
	if exists {
		t.Skipf("%s already exists on this machine", ViewAccountName)
	}
	const ufPasswdCantChange = 0x40
	accountFlags := func(t *testing.T) uint32 {
		var buf *byte
		require.NoError(t, windows.NetUserGetInfo(nil, utf16Ptr(ViewAccountName), 1, &buf))
		defer func() { _ = windows.NetApiBufferFree(buf) }()
		return (*userInfo1)(unsafe.Pointer(buf)).flags
	}

	for _, c := range []struct {
		name           string
		earlierAccount bool
	}{
		{"new account", false},
		{"account from an earlier fleetd", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Cleanup(func() { require.NoError(t, deleteViewAccount()) })
			password, err := unattend.NewPassword()
			require.NoError(t, err)
			if c.earlierAccount {
				info := userInfo1{
					name: utf16Ptr(ViewAccountName), password: utf16Ptr(password), priv: userPrivUser,
					comment: utf16Ptr(constant.WindowsSignInViewAccountComment), flags: ufScript | ufPasswdCantChange | ufDontExpirePasswd,
				}
				r, _, _ := procNetUserAdd.Call(0, 1, uintptr(unsafe.Pointer(&info)), 0)
				require.Equal(t, uintptr(nerrSuccess), r)
				require.NotZero(t, accountFlags(t)&ufPasswdCantChange)
			}

			require.NoError(t, ensureViewAccount(password))
			require.Zero(t, accountFlags(t)&ufPasswdCantChange)

			token, err := logonViewAccount(password)
			require.NoError(t, err)
			require.NoError(t, token.Close())
		})
	}
}
