package zerotouch

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/fleetdm/fleet/v4/orbit/pkg/windows/windowsmdm"
)

// RunMDMEnroll is MDMEnrollCommand: it enrolls the device in Fleet's Windows MDM with the arguments that fleetd writes to in.
func RunMDMEnroll(in io.Reader) error {
	var args windowsmdm.EnrollmentArgs
	if err := json.NewDecoder(in).Decode(&args); err != nil {
		return fmt.Errorf("read enrollment arguments: %w", err)
	}
	return windowsmdm.Enroll(args)
}
