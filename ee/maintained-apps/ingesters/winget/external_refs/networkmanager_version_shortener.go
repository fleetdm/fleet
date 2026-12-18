package externalrefs

import (
	"fmt"
	"strconv"
	"strings"

	maintained_apps "github.com/fleetdm/fleet/v4/ee/maintained-apps"
)

// NETworkManagerVersionShortener transforms the NETworkManager version from the
// winget manifest format to the version its MSI registers in Windows Programs.
//
// Winget reports: "2026.11.15.0" (the GitHub release tag)
// Installer registers: "26.11.15" (MSI ProductVersion, whose major part can't exceed 255)
//
// Fleet compares the installed version against the package version to decide
// whether an update is available, and "26.11.15" sorts below "2026.11.15.0".
func NETworkManagerVersionShortener(app *maintained_apps.FMAManifestApp) (*maintained_apps.FMAManifestApp, error) {
	parts := strings.Split(app.Version, ".")
	if len(parts) != 4 || parts[3] != "0" {
		return app, fmt.Errorf("expected NETworkManager version to be YYYY.M.D.0 but found '%s'", app.Version)
	}
	year, err := strconv.Atoi(parts[0])
	if err != nil || year < 2000 || year > 2099 {
		return app, fmt.Errorf("expected NETworkManager version to start with a 20xx year but found '%s'", app.Version)
	}

	app.Version = strings.Join([]string{strconv.Itoa(year - 2000), parts[1], parts[2]}, ".")

	return app, nil
}
