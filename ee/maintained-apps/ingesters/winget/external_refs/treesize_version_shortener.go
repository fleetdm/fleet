package externalrefs

import (
	"fmt"
	"regexp"
	"strings"

	maintained_apps "github.com/fleetdm/fleet/v4/ee/maintained-apps"
)

var treeSizeVersionRegex = regexp.MustCompile(`^\d+\.\d+\.\d+(\.\d+)?$`)

// TreeSizeVersionShortener drops the build number from the TreeSize Free winget
// version, to match the version its installer registers in Windows Programs.
//
// Winget reports: "4.8.1.610"
// Installer registers: "4.8.1" (Inno AppVersion)
//
// Fleet compares the installed version against the package version to decide
// whether an update is available, and "4.8.1" sorts below "4.8.1.610".
func TreeSizeVersionShortener(app *maintained_apps.FMAManifestApp) (*maintained_apps.FMAManifestApp, error) {
	if !treeSizeVersionRegex.MatchString(app.Version) {
		return app, fmt.Errorf("expected TreeSize Free version to be X.Y.Z or X.Y.Z.Build but found '%s'", app.Version)
	}
	parts := strings.Split(app.Version, ".")
	app.Version = strings.Join(parts[:3], ".")
	return app, nil
}
