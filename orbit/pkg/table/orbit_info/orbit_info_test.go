package orbit_info

import (
	"runtime/debug"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestModuleVersion(t *testing.T) {
	info := &debug.BuildInfo{Deps: []*debug.Module{
		{Path: "github.com/other/module", Version: "v9.9.9"},
		{Path: macadminsExtensionModule, Version: "v1.5.6"},
	}}
	require.Equal(t, "v1.5.6", moduleVersion(info, macadminsExtensionModule))

	info.Deps[1].Replace = &debug.Module{Path: "github.com/fork/osquery-extension", Version: "v1.5.7-fork"}
	require.Equal(t, "v1.5.7-fork", moduleVersion(info, macadminsExtensionModule))

	// Replaced with a local directory: no version on the replacement.
	info.Deps[1].Replace = &debug.Module{Path: "../osquery-extension"}
	require.Equal(t, "v1.5.6", moduleVersion(info, macadminsExtensionModule))

	require.Empty(t, moduleVersion(&debug.BuildInfo{}, macadminsExtensionModule))
}
