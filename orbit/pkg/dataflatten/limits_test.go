package dataflatten

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReadFileLimited(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "f")
	require.NoError(t, os.WriteFile(path, []byte("12345"), 0o600))

	data, err := ReadFileLimited(path, 5)
	require.NoError(t, err)
	require.Equal(t, "12345", string(data))

	_, err = ReadFileLimited(path, 4)
	require.ErrorContains(t, err, "exceeds maximum size of 4 bytes")
}

func TestFileEntryPointsRejectOversizedFiles(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "big")
	f, err := os.Create(path)
	require.NoError(t, err)
	require.NoError(t, f.Truncate(MaxFileSize+1))
	require.NoError(t, f.Close())

	for name, fn := range map[string]func(string, ...FlattenOpts) ([]Row, error){
		"plist": PlistFile, "xml": XmlFile, "json": JsonFile, "jsonl": JsonlFile, "ini": IniFile,
	} {
		_, err := fn(path)
		require.ErrorContains(t, err, "exceeds maximum size", name)
	}
}
