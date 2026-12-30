package externalrefs

import (
	"strings"

	maintained_apps "github.com/fleetdm/fleet/v4/ee/maintained-apps"
)

// ZeroRevisionVersionShortener drops an all-zero fourth part from the winget
// version, for apps that register a 3-part DisplayVersion.
//
// Devolutions Workspace: winget "2027.1.0.0", MSI ProductVersion "2027.1.0"
// IsoBuster: winget "5.9.1.00", Inno DisplayVersion "5.9.1"
//
// osquery's version_compare sorts "5.9.1" below "5.9.1.00", so without this the
// patch policy fails on hosts that already have the current version. If the
// installer goes back to a 4-part version, the installed "x.y.z.0" still sorts
// at or above "x.y.z", so the shortened version stays safe.
func ZeroRevisionVersionShortener(app *maintained_apps.FMAManifestApp) (*maintained_apps.FMAManifestApp, error) {
	parts := strings.Split(app.Version, ".")
	if len(parts) != 4 || parts[3] == "" || strings.Trim(parts[3], "0") != "" {
		return app, nil
	}
	app.Version = strings.Join(parts[:3], ".")
	return app, nil
}
