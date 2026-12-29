package externalrefs

import (
	maintained_apps "github.com/fleetdm/fleet/v4/ee/maintained-apps"
)

// LassoInstallerURL replaces the cask's Backblaze URL, which still serves 1.8.2,
// with the one in the vendor's appcast.
func LassoInstallerURL(app *maintained_apps.FMAManifestApp) (*maintained_apps.FMAManifestApp, error) {
	app.InstallerURL = "https://downloads.thelasso.app/Lasso.dmg"
	app.SHA256 = "no_check"

	return app, nil
}
