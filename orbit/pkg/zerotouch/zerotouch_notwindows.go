//go:build !windows

package zerotouch

import "errors"

// OOBEAccountAtConsole is always false off Windows.
func OOBEAccountAtConsole() bool { return false }

// RunBroker is only supported on Windows.
func RunBroker(BrokerOptions) error {
	return errors.New("the sign-in screen broker only runs on Windows")
}
