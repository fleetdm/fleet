//go:build darwin || windows || linux

package entratoken

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTokenFromOutput(t *testing.T) {
	token, err := tokenFromOutput("a log line\nh.p.s\n", "")
	require.NoError(t, err)
	require.Equal(t, "h.p.s", token)

	for _, stdout := range []string{"", "not a token", "h.p", "h.p.s.x", "h.p.s extra", "{\"a\":1}.p.s"} {
		_, err := tokenFromOutput("secret output\n"+stdout, "first\nwhy it failed\n")
		require.ErrorContains(t, err, "unexpected output: why it failed", stdout)
		// Only stderr explains the failure: stdout can carry a token.
		require.NotContains(t, err.Error(), "secret", stdout)
	}
}
