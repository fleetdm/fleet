package main

import (
	"os"

	"github.com/fleetdm/fleet/v4/orbit/pkg/windows/windowsmdm"
	"github.com/fleetdm/fleet/v4/orbit/pkg/zerotouch"
	"github.com/urfave/cli/v2"
)

// zeroTouchMDMEnroll returns how fleetd enrolls in Windows MDM while zero-touch runs: an enrollment that Windows refuses at the
// sign-in screen is made as the setup account. Without zero-touch it's nil, which leaves the default.
func zeroTouchMDMEnroll(zr *zerotouch.Runner) func(windowsmdm.EnrollmentArgs) error {
	if zr == nil {
		return nil
	}
	return zr.EnrollInMDM
}

// windowsMDMEnrollCommand enrolls the device in Fleet's Windows MDM. fleetd starts it as the zero-touch setup account at the
// sign-in screen, where Windows refuses the enrollment from SYSTEM; it isn't meant to be run by hand.
var windowsMDMEnrollCommand = &cli.Command{
	Name:   zerotouch.MDMEnrollCommand,
	Hidden: true,
	Usage:  "Enroll in Fleet's Windows MDM with the arguments on standard input (started by fleetd)",
	Action: func(*cli.Context) error {
		if err := zerotouch.RunMDMEnroll(os.Stdin); err != nil {
			return cli.Exit(err, 1)
		}
		return nil
	},
}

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
