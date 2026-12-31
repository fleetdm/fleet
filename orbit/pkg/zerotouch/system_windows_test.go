//go:build windows

package zerotouch

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// The sign-in screen check reads both lists to their end, so an error at the end of a list must mean a real failure.
func TestProcessAndModuleLists(t *testing.T) {
	pid := uint32(os.Getpid()) //nolint:gosec // process IDs fit in 32 bits on Windows
	var session uint32
	require.NoError(t, windows.ProcessIdToSessionId(pid, &session))
	exe, err := os.Executable()
	require.NoError(t, err)

	pids, err := processesInSession(filepath.Base(exe), session)
	require.NoError(t, err)
	require.Contains(t, pids, pid)
	pids, err = processesInSession("not-a-running-process.exe", session)
	require.NoError(t, err)
	require.Empty(t, pids)

	loaded, err := moduleLoaded(pid, "KERNEL32")
	require.NoError(t, err)
	require.True(t, loaded)
	loaded, err = moduleLoaded(pid, "not-a-loaded-module")
	require.NoError(t, err)
	require.False(t, loaded)
}

// A false yes would keep fleetd from ever opening a browser on the device.
func TestOOBEAccountAtConsoleAfterSetup(t *testing.T) {
	require.False(t, OOBEAccountAtConsole())
}

func TestProtectedDirs(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("making Administrators the owner needs an elevated process")
	}
	requireProtected := func(dir string) {
		sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
			windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
		require.NoError(t, err)
		owner, _, err := sd.Owner()
		require.NoError(t, err)
		admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
		require.NoError(t, err)
		require.True(t, owner.Equals(admins))
		control, _, err := sd.Control()
		require.NoError(t, err)
		require.NotZero(t, control&windows.SE_DACL_PROTECTED)
	}
	sys := &WindowsSystem{}

	dir := t.TempDir()
	require.NoError(t, sys.ProtectDir(dir))
	requireProtected(dir)

	dir = filepath.Join(t.TempDir(), "AutoApply")
	require.NoError(t, sys.CreateProtectedDir(dir))
	requireProtected(dir)
	require.Error(t, sys.CreateProtectedDir(dir), "only a new directory")
	trusted, err := sys.TrustedOwner(dir)
	require.NoError(t, err)
	require.True(t, trusted)

	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	require.NoError(t, err)
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	require.NoError(t, err)
	if !user.User.Sid.Equals(system) {
		dir = t.TempDir()
		require.NoError(t, windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION,
			user.User.Sid, nil, nil, nil))
		trusted, err = sys.TrustedOwner(dir)
		require.NoError(t, err)
		require.False(t, trusted, "a user's directory")
	}
}

func TestArmResetNeedsRealDirectories(t *testing.T) {
	msi := filepath.Join(t.TempDir(), "fleetd.msi")
	require.NoError(t, os.WriteFile(msi, []byte("msi"), 0o600))
	for _, junctionParent := range []bool{false, true} {
		root, target := t.TempDir(), t.TempDir()
		dir := filepath.Join(root, "Recovery", "AutoApply")
		junction := dir
		if junctionParent {
			junction = filepath.Dir(dir)
		} else {
			require.NoError(t, os.MkdirAll(filepath.Dir(dir), 0o700))
		}
		out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, target).CombinedOutput()
		require.NoError(t, err, string(out))
		sys := &fakeResetSystem{msi: msi}
		require.ErrorIs(t, armResetIn(dir, true, sys), errResetDirRefused)
		require.NoError(t, armResetIn(dir, false, sys))
		entries, err := os.ReadDir(target)
		require.NoError(t, err)
		require.Empty(t, entries)
	}
}
