package unattend

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFile(t *testing.T) {
	password, err := NewPassword()
	require.NoError(t, err)
	b, err := File{Arch: "amd64", Password: password}.Bytes()
	require.NoError(t, err, "a generated password needs no escaping")
	require.Contains(t, string(b), "<Password><Value>"+password+"</Value>")
}
