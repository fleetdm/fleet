package externalrefs

import (
	"fmt"
	"regexp"

	maintained_apps "github.com/fleetdm/fleet/v4/ee/maintained-apps"
)

var googleAdsEditorCaskVersion = regexp.MustCompile(`^2\.(\d+)$`)

// GoogleAdsEditorVersionTransformer maps the cask's marketing version ("2.14")
// to the CFBundleShortVersionString the app reports ("14.14"), which winget also
// uses. Comparing the marketing version would let every 14.x host pass.
func GoogleAdsEditorVersionTransformer(app *maintained_apps.FMAManifestApp) (*maintained_apps.FMAManifestApp, error) {
	m := googleAdsEditorCaskVersion.FindStringSubmatch(app.Version)
	if m == nil {
		return app, fmt.Errorf("unexpected Google Ads Editor cask version %q; update the 2.x to 14.x mapping", app.Version)
	}
	app.Version = "14." + m[1]
	return app, nil
}
