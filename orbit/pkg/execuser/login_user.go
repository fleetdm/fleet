//go:build !windows

package execuser

import userpkg "github.com/fleetdm/fleet/v4/orbit/pkg/user"

// LoginUser returns the name of the user logged in to the desktop, or "" if there is none.
func LoginUser() (string, error) {
	name, err := userpkg.UserLoggedInViaGui()
	if err != nil || name == nil {
		return "", err
	}
	return *name, nil
}
