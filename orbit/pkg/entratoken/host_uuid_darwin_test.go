//go:build darwin && cgo

package entratoken

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestGetIDTokenRefusesAnotherHostsNonce(t *testing.T) {
	hostID, err := hostUUID()
	require.NoError(t, err)
	_, err = uuid.Parse(hostID)
	require.NoError(t, err)

	other := "11111111-2222-3333-4444-555555555555"
	require.NotEqual(t, other, hostID)
	_, err = GetIDToken(t.Context(), Request{TenantID: testTenantID, ClientID: testClientID, RedirectURI: DefaultRedirectURI, Nonce: other + ".mac"})
	require.ErrorIs(t, err, errNonceForAnotherHost)
}
