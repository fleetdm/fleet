package unattend

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFile(t *testing.T) {
	password, err := NewPassword()
	require.NoError(t, err)
	// Administrators is pinned by fleetd's reset answer file (reset_test.go); another group checks it isn't hardcoded.
	b, err := File{Arch: "amd64", Password: password, Group: "Users"}.Bytes()
	require.NoError(t, err, "a generated password needs no escaping")
	require.Contains(t, string(b), "<Group>Users</Group><Password><Value>"+password+"</Value>")

	for _, group := range []string{"", "Users</Group>", "A&B"} {
		_, err := File{Arch: "amd64", Password: password, Group: group}.Bytes()
		require.Error(t, err, group)
	}
}
