//go:build windows

package zerotouch

import (
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"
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
	add := exec.Command("net", "user", SetupAccountName, password, "/add", "/comment:Another app") //nolint:gosec // fixed command
	out, err := add.CombinedOutput()
	require.NoError(t, err, string(out))
	t.Cleanup(func() { _ = exec.Command("net", "user", SetupAccountName, "/delete").Run() }) //nolint:gosec // fixed command

	changed, err := changeSetupAccountPassword()
	require.NoError(t, err)
	require.False(t, changed, "the password of an account fleetd didn't create stays")

	require.NoError(t, deleteOwnAccount(SetupAccountName, SetupAccountDescription))
	exists, err = localAccountExists(SetupAccountName)
	require.NoError(t, err)
	require.True(t, exists, "an account fleetd didn't create is left alone")
}
