package service

import (
	"context"
	"encoding/hex"
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/google/uuid"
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

func TestRegisterMicrosoftConditionalAccessDeviceHostDeleted(t *testing.T) {
	signer := newTestEntraSigner(t)
	regToken, tokenHash, err := newMicrosoftRegistrationToken()
	require.NoError(t, err)
	reg := fleet.MicrosoftConditionalAccessRegistration{
		Token: regToken,
		IDToken: signer.sign(t, testEntraDeviceTokenClaims(testEntraTenantID, testEntraClientID, uuid.NewString(),
			"user@example.com", hex.EncodeToString(tokenHash), time.Now())),
	}

	for _, c := range []struct {
		name               string
		stateErr, storeErr error
		want               fleet.MicrosoftConditionalAccessRegisterResult
	}{
		{"not deleted", nil, nil, fleet.MicrosoftConditionalAccessRegisterDone},
		{"deleted before the enrollment check", newNotFoundError(), nil, fleet.MicrosoftConditionalAccessRegisterNotAllowed},
		{"deleted before the device ID is stored", nil, newNotFoundError(), fleet.MicrosoftConditionalAccessRegisterNotAllowed},
		{"enrollment check fails", errors.New("db down"), nil, fleet.MicrosoftConditionalAccessRegisterError},
		{"storing the device ID fails", nil, errors.New("db down"), fleet.MicrosoftConditionalAccessRegisterError},
	} {
		t.Run(c.name, func(t *testing.T) {
			ds := new(mock.Store)
			cfg := config.TestConfig()
			cfg.MicrosoftCompliancePartner.ClientID = testEntraClientID
			svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil)
			ctx = license.NewContext(ctx, &fleet.LicenseInfo{Tier: fleet.TierPremium})

			ds.ConditionalAccessMicrosoftGetFunc = func(ctx context.Context) (*fleet.ConditionalAccessMicrosoftIntegration, error) {
				return &fleet.ConditionalAccessMicrosoftIntegration{TenantID: testEntraTenantID, ProxyServerSecret: "secret", SetupDone: true}, nil
			}
			ds.ConsumeMicrosoftConditionalAccessRegistrationTokenFunc = func(ctx context.Context, tenantID string, tokenHash []byte) (string, error) {
				return "host-uuid", nil
			}
			ds.HostByUUIDFunc = func(ctx context.Context, uuid string) (*fleet.Host, error) {
				return &fleet.Host{ID: 1, UUID: uuid, Platform: "ios"}, nil
			}
			ds.GetAppleMobileConditionalAccessStateFunc = func(ctx context.Context, hostID uint) (*fleet.AppleMobileConditionalAccessState, error) {
				if c.stateErr != nil {
					return nil, c.stateErr
				}
				return &fleet.AppleMobileConditionalAccessState{Enrolled: true}, nil
			}
			ds.CreateHostConditionalAccessStatusFunc = func(ctx context.Context, hostID uint, deviceID, userPrincipalName string, verified bool) (bool, error) {
				return c.storeErr == nil, c.storeErr
			}

			got, err := svc.RegisterMicrosoftConditionalAccessDevice(ctx, "secret", reg)
			require.NoError(t, err)
			require.Equal(t, c.want, got)
		})
	}
}
