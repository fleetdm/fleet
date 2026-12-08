//go:build windows

package entratoken

import "github.com/fleetdm/fleet/v4/orbit/pkg/platform"

// hostUUID returns the SMBIOS UUID, which osquery reports as the host UUID.
func hostUUID() (string, error) {
	uuid, _, err := platform.GetSMBiosUUID()
	return uuid, err
}
