package externalrefs

import (
	"testing"

	maintained_apps "github.com/fleetdm/fleet/v4/ee/maintained-apps"
	"github.com/stretchr/testify/require"
)

func TestRoyalTSXVersionTransformer(t *testing.T) {
	for in, want := range map[string]string{
		"26.0.1001.0": "26.0.1",
		"26.0.1000.0": "26.0",
		"26.1.1012.0": "26.1.12",
		"26.0.22.0":   "26.0.22",
		"6.4.5.1000":  "6.4.5",
		"26.0.1":      "26.0.1",
	} {
		t.Run(in, func(t *testing.T) {
			out, err := RoyalTSXVersionTransformer(&maintained_apps.FMAManifestApp{Version: in, Slug: "royal-tsx/darwin"})
			require.NoError(t, err)
			require.Equal(t, want, out.Version)
		})
	}

	_, err := RoyalTSXVersionTransformer(&maintained_apps.FMAManifestApp{Slug: "royal-tsx/darwin"})
	require.Error(t, err)
}
