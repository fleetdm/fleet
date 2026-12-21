package main

import (
	"context"
	"errors"
	"testing"

	fleetclient "github.com/fleetdm/fleet/v4/client"
	"github.com/fleetdm/fleet/v4/orbit/pkg/entratoken"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/require"
)

func TestLinuxEntraIDToken(t *testing.T) {
	const hardwareUUID = "5080d39e-d146-58c3-bd4f-1acaa9546c59"
	req := fleet.OrbitEntraDeviceTokenRequest{
		TenantID: "6f1c2a3b-4d5e-4f60-8a7b-9c0d1e2f3a4b",
		ClientID: "d6f479f6-9b7c-459d-baa4-9146b15e93bb",
		Nonce:    "5080D39E-D146-58C3-BD4F-1ACAA9546C59.mac",
	}
	returns := func(token string, err error) func(context.Context, entratoken.Request) (string, error) {
		return func(_ context.Context, r entratoken.Request) (string, error) {
			require.Equal(t, entratoken.Request{
				TenantID: req.TenantID, ClientID: req.ClientID, RedirectURI: entratoken.DefaultRedirectURI, Nonce: req.Nonce,
			}, r)
			return token, err
		}
	}
	notCalled := func(context.Context, entratoken.Request) (string, error) {
		t.Fatal("must not request a token")
		return "", nil
	}

	token, err := linuxEntraIDToken(req, hardwareUUID, returns("h.p.s", nil))
	require.NoError(t, err)
	require.Equal(t, "h.p.s", token)

	_, err = linuxEntraIDToken(req, hardwareUUID, returns("", entratoken.ErrNoHimmelblau))
	require.ErrorIs(t, err, fleetclient.ErrEntraTokenUnavailable)
	_, err = linuxEntraIDToken(req, hardwareUUID, returns("", entratoken.ErrNoUserLoggedIn))
	require.ErrorIs(t, err, fleetclient.ErrEntraTokenNoUser)
	other := errors.New("authorize: AADSTS50058")
	_, err = linuxEntraIDToken(req, hardwareUUID, returns("", other))
	require.ErrorIs(t, err, other)

	// Orbit only asks for a token for its own host, and only with IDs that are safe to put on a command line.
	_, err = linuxEntraIDToken(req, "11111111-2222-3333-4444-555555555555", notCalled)
	require.ErrorContains(t, err, "not generated for this host")
	bad := req
	bad.TenantID = "--flag"
	_, err = linuxEntraIDToken(bad, hardwareUUID, notCalled)
	require.ErrorContains(t, err, "invalid tenant ID")
}
