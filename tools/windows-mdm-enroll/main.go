package main

import (
	"flag"
	"fmt"

	"github.com/fleetdm/fleet/v4/orbit/pkg/windows/windowsmdm"
)

func main() {
	var (
		discoveryURL = flag.String("discovery-url", "", "The Windows MDM discovery URL")
		hostUUID     = flag.String("host-uuid", "", "The Host UUID")
		unenroll     = flag.Bool("unenroll", false, "Unenroll from MDM instead of enrolling")
	)
	flag.Parse()

	if *unenroll {
		err := windowsmdm.Unenroll(windowsmdm.EnrollmentArgs{})
		fmt.Println("unenrollment: ", err)
		return
	}

	err := windowsmdm.Enroll(windowsmdm.EnrollmentArgs{
		DiscoveryURL: *discoveryURL,
		HostUUID:     *hostUUID,
	})
	fmt.Println("enrollment: ", err)
}
