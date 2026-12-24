//go:build !windows

package main

import (
	"github.com/fleetdm/fleet/v4/orbit/pkg/update"
	"github.com/fleetdm/fleet/v4/orbit/pkg/zerotouch"
)

func decideWindowsZeroTouch(string, bool, <-chan struct{}) bool { return false }

func windowsZeroTouchInstallKey(string, bool, <-chan struct{}) string { return "" }

func startWindowsZeroTouch(string, string, bool, zerotouch.Client, *update.Runner, func(*zerotouch.Runner), func() (string, error),
	func(string), bool,
) error {
	return nil
}
