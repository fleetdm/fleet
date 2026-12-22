//go:build darwin

package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/fleetdm/fleet/v4/ee/maintained-apps/systemextensions"
	"github.com/stretchr/testify/require"
)

func TestCheckSystemExtensionsWithoutExtension(t *testing.T) {
	t.Chdir(t.TempDir())
	logger := slog.New(slog.DiscardHandler)
	ac := &AppCommander{Name: "Example", Slug: "example/darwin"}
	app := filepath.Join(t.TempDir(), "Example.app")
	require.NoError(t, os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o755))

	require.NoError(t, checkSystemExtensions(t.Context(), logger, ac, []string{app}))

	helper := filepath.Join(app, "Contents", "PlugIns", "DeactivateSystemExtension_1_0.app")
	require.NoError(t, os.MkdirAll(filepath.Join(helper, "Contents", "Library", "SystemExtensions", "old.dext"), 0o755))
	require.NoError(t, checkSystemExtensions(t.Context(), logger, ac, []string{app}))

	profile, err := systemextensions.Render(ac.Name, ac.Slug, systemextensions.NewPolicy([]systemextensions.Extension{
		{TeamID: "TEAM000001", BundleID: "com.example.net", Types: []string{systemextensions.TypeNetwork}},
	}))
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(systemextensions.ProfilesPath, 0o755))
	require.NoError(t, os.WriteFile(systemextensions.ProfilePath(ac.Slug), profile, 0o644))
	require.ErrorContains(t, checkSystemExtensions(t.Context(), logger, ac, []string{app}), "no longer ships")

	// Nothing was installed, so there's nothing to compare the profile with.
	require.NoError(t, checkSystemExtensions(t.Context(), logger, ac, []string{app + ".removed"}))
}

func TestSystemExtensionTypes(t *testing.T) {
	yes := func(key string) map[string]any { return map[string]any{key: true} }
	require.Equal(t, []string{systemextensions.TypeNetwork},
		systemExtensionTypes("a.systemextension", map[string]any{"NetworkExtension": map[string]any{}}, nil))
	require.Equal(t, []string{systemextensions.TypeEndpointSecurity},
		systemExtensionTypes("a.systemextension", nil, yes("com.apple.developer.endpoint-security.client")))
	require.Equal(t, []string{systemextensions.TypeDriver}, systemExtensionTypes("a.dext", nil, nil))
	require.Empty(t, systemExtensionTypes("a.systemextension", map[string]any{"CMIOExtension": map[string]any{}}, nil))
}
