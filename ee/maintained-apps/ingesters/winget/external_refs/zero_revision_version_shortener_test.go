package externalrefs

import (
	"testing"

	maintained_apps "github.com/fleetdm/fleet/v4/ee/maintained-apps"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestZeroRevisionVersionShortener(t *testing.T) {
	cases := []struct {
		name    string
		version string
		want    string
	}{
		{name: "single zero revision", version: "2027.1.0.0", want: "2027.1.0"},
		{name: "double zero revision", version: "5.9.1.00", want: "5.9.1"},
		{name: "non-zero revision kept", version: "5.9.1.01", want: "5.9.1.01"},
		{name: "3-part unchanged", version: "5.9.1", want: "5.9.1"},
		{name: "2-part unchanged", version: "5.9", want: "5.9"},
		{name: "5-part unchanged", version: "1.2.3.0.0", want: "1.2.3.0.0"},
		{name: "empty revision unchanged", version: "1.2.3.", want: "1.2.3."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := &maintained_apps.FMAManifestApp{Version: tc.version}
			result, err := ZeroRevisionVersionShortener(app)
			require.NoError(t, err)
			assert.Equal(t, tc.want, result.Version)
		})
	}
}
