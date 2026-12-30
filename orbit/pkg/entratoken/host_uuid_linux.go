//go:build linux

package entratoken

// checkNonceHost accepts any nonce: the entra-device-token command runs as the logged-in user,
// who can't read the DMI UUID. Orbit matches the nonce to the host UUID it enrolls with instead.
func checkNonceHost(string) error {
	return nil
}
