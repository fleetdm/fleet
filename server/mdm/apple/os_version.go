package apple_mdm

import (
	"fmt"
	"regexp"
	"strconv"

	"github.com/fleetdm/fleet/v4/server/fleet"
)

// appleBuildRe matches an Apple OS build such as 23F77 or 26A5279m.
var appleBuildRe = regexp.MustCompile(`^(\d{2})([A-Z])\d`)

/*
OSVersionFromBuild returns the OS version of an Apple OS build such as 23F77, for requests that report the build but not the version, or "" if it can't read one.

A build's number counts OS releases and its letter counts the release's updates, so the minor version is approximate (macOS 13.1 is 22C) but exact at the versions ACME needs (macOS 14.0 is 23A, iOS 16.0 is 20A and iPadOS 16.1 is 20B).
*/
func OSVersionFromBuild(product, build string) string {
	m := appleBuildRe.FindStringSubmatch(build)
	if m == nil {
		return ""
	}
	number, err := strconv.Atoi(m[1])
	if err != nil {
		return ""
	}
	minor := int(m[2][0] - 'A')

	var major int
	if isMac, _, _, _ := fleet.IsMacIdentifier(product); isMac {
		// macOS 11 to 15 are builds 20 to 24, and macOS 26 is build 25.
		major = number - 9
		if number >= 25 {
			major = number + 1
		}
	} else {
		// iOS and iPadOS 14 to 18 are builds 18 to 22, and 26 is build 23.
		major = number - 4
		if number >= 23 {
			major = number + 3
		}
	}
	return fmt.Sprintf("%d.%d", major, minor)
}
