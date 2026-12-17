//go:build !windows

package main

import (
	"github.com/fleetdm/fleet/v4/orbit/pkg/update"
	"github.com/fleetdm/fleet/v4/orbit/pkg/zerotouch"
)

func decideWindowsZeroTouch(string, bool) bool { return false }

func startWindowsZeroTouch(string, string, zerotouch.Client, *update.Runner, func(*zerotouch.Runner), func() (string, error),
	func(string), bool, bool, bool,
) error {
	return nil
}
