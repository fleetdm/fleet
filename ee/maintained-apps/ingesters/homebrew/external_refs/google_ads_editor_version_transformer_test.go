package externalrefs

import (
	"testing"

	maintained_apps "github.com/fleetdm/fleet/v4/ee/maintained-apps"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGoogleAdsEditorVersionTransformer(t *testing.T) {
	for _, tc := range []struct {
		version  string
		expected string
		wantErr  bool
	}{
		{"2.14", "14.14", false},
		{"2.8", "14.8", false},
		{"2.10", "14.10", false},
		{"3.0", "3.0", true},
		{"2.14.1", "2.14.1", true},
		{"14.14", "14.14", true},
	} {
		t.Run(tc.version, func(t *testing.T) {
			app := &maintained_apps.FMAManifestApp{Version: tc.version}
			out, err := GoogleAdsEditorVersionTransformer(app)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.expected, out.Version)
		})
	}
}
