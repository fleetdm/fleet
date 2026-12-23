package externalrefs

import (
	"fmt"
	"regexp"
	"strconv"

	maintained_apps "github.com/fleetdm/fleet/v4/ee/maintained-apps"
)

// Stable builds since 26.0 carry the patch number plus 1000 as the third segment.
var royalTSXStableBuild = regexp.MustCompile(`^(\d+\.\d+)\.(1\d{3})\.\d+$`)

// RoyalTSXVersionTransformer converts the cask version, which is CFBundleVersion,
// to the CFBundleShortVersionString that software inventory reports:
// "26.0.1001.0" → "26.0.1", "26.0.1000.0" → "26.0", "6.4.5.1000" → "6.4.5".
func RoyalTSXVersionTransformer(app *maintained_apps.FMAManifestApp) (*maintained_apps.FMAManifestApp, error) {
	m := royalTSXStableBuild.FindStringSubmatch(app.Version)
	if m == nil {
		return makeVersionShortener(3)(app)
	}

	build, err := strconv.Atoi(m[2])
	if err != nil {
		return app, fmt.Errorf("parsing Royal TSX build %q: %w", app.Version, err)
	}

	app.Version = m[1]
	if patch := build - 1000; patch > 0 {
		app.Version = fmt.Sprintf("%s.%d", m[1], patch)
	}
	return app, nil
}
