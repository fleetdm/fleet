package tables

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMigrationServerPrivateKey(t *testing.T) {
	t.Cleanup(func() { SetServerPrivateKey("") })

	SetServerPrivateKey("")
	_, err := migrationServerPrivateKey()
	require.Error(t, err)

	SetServerPrivateKey("0123456789abcdef0123456789abcdef")
	key, err := migrationServerPrivateKey()
	require.NoError(t, err)
	require.Equal(t, "0123456789abcdef0123456789abcdef", key)
}
