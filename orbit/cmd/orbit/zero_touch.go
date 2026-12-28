package main

import (
	"github.com/fleetdm/fleet/v4/orbit/pkg/zerotouch"
	"github.com/urfave/cli/v2"
)

// windowsSignInBrokerCommand runs the Windows zero-touch sign-in screen's web view. fleetd starts it as SYSTEM on the
// sign-in desktop; it isn't meant to be run by hand.
var windowsSignInBrokerCommand = &cli.Command{
	Name:   zerotouch.BrokerCommand,
	Hidden: true,
	Usage:  "Run the Windows zero-touch sign-in screen (started by fleetd)",
	Flags: []cli.Flag{
		&cli.StringFlag{Name: "root-dir", Required: true},
		&cli.StringFlag{Name: "view", Required: true},
		&cli.BoolFlag{Name: "prewarm"},
		&cli.StringFlag{Name: "prewarm-url"},
	},
	Action: func(c *cli.Context) error {
		return zerotouch.RunBroker(zerotouch.BrokerOptions{
			RootDir:    c.String("root-dir"),
			ViewPath:   c.String("view"),
			Prewarm:    c.Bool("prewarm"),
			PrewarmURL: c.String("prewarm-url"),
		})
	},
}
