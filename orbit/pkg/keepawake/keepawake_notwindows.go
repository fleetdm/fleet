//go:build !windows

package keepawake

import "errors"

// acquire isn't there yet for Linux, and on macOS the setup experience runs caffeinate with its window.
func acquire(string, bool) (release func(), err error) {
	return nil, errors.ErrUnsupported
}
