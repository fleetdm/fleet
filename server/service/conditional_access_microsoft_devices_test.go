package service

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMicrosoftDeviceSignInURL(t *testing.T) {
	for _, proxyURI := range []string{"https://fleetdm.com", "https://fleetdm.com/"} {
		got, err := microsoftDeviceSignInURL(proxyURI, "tenant-id", "a+b/c")
		require.NoError(t, err)
		u, err := url.Parse(got)
		require.NoError(t, err)
		require.Equal(t, "https://fleetdm.com/api/v1/microsoft-compliance-partner/device-sign-in", u.Scheme+"://"+u.Host+u.Path)
		require.Equal(t, url.Values{"entraTenantId": {"tenant-id"}, "token": {"a+b/c"}}, u.Query())
	}
	for _, proxyURI := range []string{"", "fleetdm.com", "ftp://fleetdm.com", "https://"} {
		_, err := microsoftDeviceSignInURL(proxyURI, "tenant-id", "token")
		require.Error(t, err, proxyURI)
	}
}

func TestNewMicrosoftRegistrationToken(t *testing.T) {
	regToken, tokenHash, err := newMicrosoftRegistrationToken()
	require.NoError(t, err)
	require.Len(t, regToken, 43)
	require.Equal(t, hashMicrosoftRegistrationToken(regToken), tokenHash)
	other, _, err := newMicrosoftRegistrationToken()
	require.NoError(t, err)
	require.NotEqual(t, regToken, other)
}
