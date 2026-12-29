package externalrefs

import (
	"testing"

	maintained_apps "github.com/fleetdm/fleet/v4/ee/maintained-apps"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNETworkManagerVersionShortener(t *testing.T) {
	cases := []struct {
		name    string
		version string
		want    string
		wantErr string
	}{
		{name: "current release", version: "2026.11.15.0", want: "26.11.15"},
		{name: "single-digit month", version: "2025.8.10.0", want: "25.8.10"},
		{name: "decade boundary", version: "2030.1.2.0", want: "30.1.2"},
		{name: "non-zero fourth part", version: "2026.11.15.1", wantErr: "YYYY.M.D.0"},
		{name: "three parts", version: "26.11.15", wantErr: "YYYY.M.D.0"},
		{name: "already short with fourth part", version: "26.11.15.0", wantErr: "20xx year"},
		{name: "non-numeric year", version: "v2026.11.15.0", wantErr: "20xx year"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := &maintained_apps.FMAManifestApp{
				UniqueIdentifier: "NETworkManager",
				Slug:             "networkmanager/windows",
				Version:          tc.version,
			}
			result, err := NETworkManagerVersionShortener(app)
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
