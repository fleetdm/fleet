//go:build windows

package entratoken

// checkNonceHost accepts any nonce: orbit has already matched it to the host UUID it enrolled with.
// That UUID can't be derived here: when the SMBIOS UUID is a placeholder (all zeros on some VMs),
// osquery reports a random UUID kept in its database instead.
func checkNonceHost(string) error {
	return nil
}
