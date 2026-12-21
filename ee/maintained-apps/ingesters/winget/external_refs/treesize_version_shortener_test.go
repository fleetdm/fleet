package externalrefs

import (
	"testing"

	maintained_apps "github.com/fleetdm/fleet/v4/ee/maintained-apps"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTreeSizeVersionShortener(t *testing.T) {
	cases := []struct {
		name    string
		version string
		want    string
		wantErr string
	}{
		{name: "current release", version: "4.8.1.610", want: "4.8.1"},
		{name: "zero build", version: "4.8.1.0", want: "4.8.1"},
		{name: "already three parts", version: "4.8.1", want: "4.8.1"},
		{name: "two parts", version: "4.8", wantErr: "X.Y.Z"},
		{name: "five parts", version: "4.8.1.610.1", wantErr: "X.Y.Z"},
		{name: "non-numeric", version: "v4.8.1.610", wantErr: "X.Y.Z"},
		{name: "empty", version: "", wantErr: "X.Y.Z"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := &maintained_apps.FMAManifestApp{
				UniqueIdentifier: "TreeSize Free",
				Slug:             "treesize-free/windows",
				Version:          tc.version,
			}
			result, err := TreeSizeVersionShortener(app)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				assert.Equal(t, tc.version, result.Version)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, result.Version)
		})
	}
}
