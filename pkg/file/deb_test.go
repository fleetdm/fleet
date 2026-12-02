package file_test

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/file"
	"github.com/stretchr/testify/require"
)

func TestExtractDebMetadataZstdControl(t *testing.T) {
	path := filepath.Join("testdata", "software-installers", "zstd_control_test.deb")
	raw, err := os.ReadFile(path)
	require.NoError(t, err)

	f, err := os.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { f.Close() })

	meta, err := file.ExtractDebMetadata(f)
	require.NoError(t, err)
	require.Equal(t, "zstd-control-test", meta.Name)
	require.Equal(t, "1.2.3", meta.Version)
	require.Equal(t, []string{"zstd-control-test"}, meta.PackageIDs)
	sum := sha256.Sum256(raw)
	require.Equal(t, sum[:], meta.SHASum)
}
