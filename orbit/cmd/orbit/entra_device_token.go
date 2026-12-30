package main

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	fleetclient "github.com/fleetdm/fleet/v4/client"
	"github.com/fleetdm/fleet/v4/orbit/pkg/entratoken"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/urfave/cli/v2"
)

// entraDeviceTokenCommand is run by orbit as the logged-in user (see entratoken.Runner, and the
// enroll loop on Linux), because Entra only gives that user's session its SSO credentials.
var entraDeviceTokenCommand = &cli.Command{
	Name:   "entra-device-token",
	Usage:  "Print an Entra ID token with the device ID claim (macOS, Windows, and Linux with Himmelblau; must run as the user logged in to Entra)",
	Hidden: true,
	Flags: []cli.Flag{
		&cli.StringFlag{Name: "tenant-id", Required: true},
		&cli.StringFlag{Name: "client-id", Required: true},
		&cli.StringFlag{Name: "nonce", Required: true},
		&cli.StringFlag{Name: "redirect-uri", Value: entratoken.DefaultRedirectURI},
	},
	Action: func(c *cli.Context) error {
		ctx, cancel := context.WithTimeout(c.Context, 30*time.Second)
		defer cancel()
		token, err := entratoken.GetIDToken(ctx, entratoken.Request{
			TenantID:    c.String("tenant-id"),
			ClientID:    c.String("client-id"),
			RedirectURI: c.String("redirect-uri"),
			Nonce:       c.String("nonce"),
		})
		if err != nil {
			if runtime.GOOS == "linux" {
				// Orbit can't capture this command's stderr on Linux. The error never includes the token.
				fmt.Println(entratoken.ChildErrorPrefix + strings.ReplaceAll(err.Error(), "\n", " "))
			}
			// main exits 0 on errors; the caller needs a non-zero exit to report stderr.
			return cli.Exit(err, 1)
		}
		fmt.Println(token)
		return nil
	},
}

// setLinuxEntraIDTokenFunc makes the client authenticate the end user of a Linux host joined to Entra with Himmelblau with
// an Entra-signed ID token for the logged-in user, in place of the browser.
func setLinuxEntraIDTokenFunc(orbitClient *fleetclient.OrbitClient, hardwareUUID string, bypassEndUserAuth bool) {
	if runtime.GOOS != "linux" || bypassEndUserAuth {
		return
	}
	orbitClient.SetEntraIDTokenFunc(func(req fleet.OrbitEntraDeviceTokenRequest) (string, error) {
		return linuxEntraIDToken(req, hardwareUUID, entratoken.GetIDTokenAsLoggedInUser)
	})
}

// linuxEntraIDToken gets the Entra ID token Fleet requested to authenticate the end user at enrollment. Fleet's tenant and
// client IDs only shape the request sent to Entra, and Fleet ignores tokens issued for another tenant or app.
func linuxEntraIDToken(
	req fleet.OrbitEntraDeviceTokenRequest, hardwareUUID string,
	getToken func(context.Context, entratoken.Request) (string, error),
) (string, error) {
	r := entratoken.Request{
		TenantID:    req.TenantID,
		ClientID:    req.ClientID,
		RedirectURI: entratoken.DefaultRedirectURI,
		Nonce:       req.Nonce,
	}
	if err := r.Validate(); err != nil {
		return "", fmt.Errorf("entra token request: %w", err)
	}
	if !entratoken.NonceIsForHost(req.Nonce, hardwareUUID) {
		return "", errors.New("entra token request: nonce was not generated for this host")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	token, err := getToken(ctx, r)
	switch {
	case errors.Is(err, entratoken.ErrNoHimmelblau):
		return "", fleetclient.ErrEntraTokenUnavailable
	case errors.Is(err, entratoken.ErrNoUserLoggedIn):
		return "", fleetclient.ErrEntraTokenNoUser
	}
	return token, err
}
