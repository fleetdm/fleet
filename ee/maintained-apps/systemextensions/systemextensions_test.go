package systemextensions

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	maintained_apps "github.com/fleetdm/fleet/v4/ee/maintained-apps"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/stretchr/testify/require"
)

const repoRoot = "../../.."

// Every published profile has to belong to a macOS app in the catalog, be
// accepted by Fleet, and be exactly what Render writes, so its identifiers
// never change.
func TestPublishedProfiles(t *testing.T) {
	appsJSON, err := os.ReadFile(filepath.Join(repoRoot, maintained_apps.OutputPath, "apps.json"))
	require.NoError(t, err)
	var list maintained_apps.FMAListFile
	require.NoError(t, json.Unmarshal(appsJSON, &list))
	names := make(map[string]string, len(list.Apps))
	for _, app := range list.Apps {
		names[app.Slug] = app.Name
	}

	files, err := filepath.Glob(filepath.Join(repoRoot, ProfilesPath, "*.mobileconfig"))
	require.NoError(t, err)
	require.NotEmpty(t, files)

	identifiers := map[string]string{}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			slug, ok := SlugForProfile(file)
			require.True(t, ok, "name the file <app>%s", profileSuffix)
			require.Contains(t, names, slug)
			require.Equal(t, filepath.Base(file), filepath.Base(ProfilePath(slug)))

			profile, err := os.ReadFile(file)
			require.NoError(t, err)
			policy, err := Parse(profile)
			require.NoError(t, err)
			rendered, err := Render(names[slug], slug, policy)
			require.NoError(t, err)
			require.Equal(t, string(rendered), string(profile))

			parsed, err := mobileconfig.Mobileconfig(profile).ParseConfigProfile()
			require.NoError(t, err)
			require.NotContains(t, identifiers, parsed.PayloadIdentifier)
			identifiers[parsed.PayloadIdentifier] = file
		})
	}
}

func TestRenderAndParse(t *testing.T) {
	policy := NewPolicy([]Extension{
		{TeamID: "TEAM000002", BundleID: "com.example.camera"},
		{TeamID: "TEAM000002", BundleID: "com.example.filter", Types: []string{TypeNetwork}},
		{TeamID: "TEAM000001", BundleID: "com.example.net", Types: []string{TypeNetwork}},
		{TeamID: "TEAM000001", BundleID: "com.example.net", Types: []string{TypeNetwork}},
		{TeamID: "TEAM000001", BundleID: "com.example.es", Types: []string{TypeEndpointSecurity}},
	})
	require.Equal(t, Policy{
		BundleIDs: map[string][]string{
			"TEAM000001": {"com.example.es", "com.example.net"},
			"TEAM000002": {"com.example.camera", "com.example.filter"},
		},
		// TEAM000002 has a camera extension, which a type list would block.
		Types: map[string][]string{"TEAM000001": {TypeEndpointSecurity, TypeNetwork}},
	}, policy)

	profile, err := Render("A & B", "a@b/darwin", policy)
	require.NoError(t, err)
	parsed, err := Parse(profile)
	require.NoError(t, err)
	require.True(t, policy.Equal(parsed))
	require.False(t, policy.Equal(NewPolicy(nil)))

	mc, err := mobileconfig.Mobileconfig(profile).ParseConfigProfile()
	require.NoError(t, err)
	require.Equal(t, "A & B - Allow system extensions", mc.PayloadDisplayName)
	require.Equal(t, "com.fleetdm.fleet-maintained-apps.a-b.system-extensions", mc.PayloadIdentifier)

	_, err = Render("A", "a/darwin", NewPolicy(nil))
	require.Error(t, err)
	_, err = Parse([]byte(`<plist version="1.0"><dict><key>PayloadContent</key><array/></dict></plist>`))
	require.Error(t, err)
}
