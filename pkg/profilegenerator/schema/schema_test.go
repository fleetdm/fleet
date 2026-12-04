package schema

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSchemasParse(t *testing.T) {
	for name, data := range map[string][]byte{
		"apple-payload-manifests.json": AppleMobileconfigPayloads(),
		"apple-ddm-declarations.json":  AppleDeclarations(),
		"windows-csp-nodes.json":       WindowsCSPNodes(),
		"windows-admx-templates.json":  WindowsADMXTemplates(),
		"android-policy-schema.json":   AndroidPolicy(),
	} {
		assert.True(t, json.Valid(data), name)
	}
}

// fleetctl imports the Fleet server's packages, so it would carry these files if any code it can reach used them.
// The linker leaves out embedded data nothing reachable references, which is what this checks.
func TestFleetctlLeavesOutSchemas(t *testing.T) {
	if testing.Short() {
		t.Skip("builds fleetctl")
	}
	binary := filepath.Join(t.TempDir(), "fleetctl")
	build := exec.Command("go", "build", "-o", binary, "github.com/fleetdm/fleet/v4/cmd/fleetctl")
	out, err := build.CombinedOutput()
	require.NoError(t, err, string(out))
	built, err := os.ReadFile(binary)
	require.NoError(t, err)

	for name, data := range map[string][]byte{
		"apple-payload-manifests.json": AppleMobileconfigPayloads(),
		"apple-ddm-declarations.json":  AppleDeclarations(),
		"windows-csp-nodes.json":       WindowsCSPNodes(),
		"windows-admx-templates.json":  WindowsADMXTemplates(),
		"android-policy-schema.json":   AndroidPolicy(),
	} {
		// A stretch from the middle of the file, which only the whole file embedded would put in the binary.
		middle := data[len(data)/2 : len(data)/2+256]
		assert.False(t, bytes.Contains(built, middle), "fleetctl contains %s", name)
	}
}
