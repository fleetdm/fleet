//go:build !windows && !linux && (!darwin || !cgo)

package entratoken

import "errors"

func checkNonceHost(string) error {
	return errors.New("host UUID is only supported on macOS, Windows and Linux")
}
