package schema

import (
	"encoding/json"
	"io/fs"
	"regexp"
	"testing"

	"github.com/fleetdm/fleet/v4/server/archtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestADMXTemplates(t *testing.T) {
	var index struct {
		Templates []struct{ Path string }
	}
	require.NoError(t, json.Unmarshal(WindowsADMXTemplates(), &index))
	require.NotEmpty(t, index.Templates)
	var indexed []string
	for _, template := range index.Templates {
		data, err := ADMXTemplate(template.Path)
		require.NoError(t, err, template.Path)
		assert.Contains(t, string(data), "<policyDefinitions", template.Path)
		indexed = append(indexed, template.Path)
	}
	// Every embedded template is one the index names, so none is carried for nothing.
	require.NoError(t, fs.WalkDir(admxTemplates, ".", func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			assert.Contains(t, indexed, path)
		}
		return err
	}))
	_, err := ADMXTemplate("windows-csp-nodes.json")
	assert.Error(t, err)
}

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

// fleetctl imports the Fleet server's packages, so it would carry these files if it could reach this package.
func TestFleetctlLeavesOutSchemas(t *testing.T) {
	t.Parallel()
	archtest.NewPackageTest(t, archtest.ModuleName+"/cmd/fleetctl/...").
		OnlyInclude(regexp.MustCompile(`^github\.com/fleetdm/`)).
		ShouldNotDependOn(archtest.ModuleName + "/pkg/profilegenerator/schema").
		Check()
}
