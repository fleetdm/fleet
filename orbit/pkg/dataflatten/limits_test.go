package dataflatten

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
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

func TestFlattenDepthLimit(t *testing.T) {
	t.Parallel()
	nestedJSON := func(n int) []byte {
		return []byte(strings.Repeat("[", n) + "1" + strings.Repeat("]", n))
	}

	_, err := Json(nestedJSON(MaxFlattenDepth))
	require.NoError(t, err)

	_, err = Json(nestedJSON(MaxFlattenDepth + 1))
	require.ErrorContains(t, err, "nesting exceeds maximum depth")
}

func TestFlattenDepthCountsNestedPlists(t *testing.T) {
	t.Parallel()
	const innerPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>a</key><string>x</string></dict></plist>`
	nest := func(n int) any {
		var v any = innerPlist
		for range n {
			v = []any{v}
		}
		return v
	}

	// The plist string itself fits, but expanding it adds a level for the
	// plist's dict and another for the dict's value.
	_, err := Flatten(nest(MaxFlattenDepth-1), WithNestedPlist())
	require.ErrorContains(t, err, "nesting exceeds maximum depth")

	_, err = Flatten(nest(MaxFlattenDepth - 1))
	require.NoError(t, err)

	rows, err := Flatten(nest(MaxFlattenDepth-2), WithNestedPlist())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "x", rows[0].Value)
}

func TestNestedPlistLimit(t *testing.T) {
	t.Parallel()
	// chain(n) is a plist whose "a" value is chain(n-1), down to "x".
	chain := func(n int) string {
		s := "x"
		for range n {
			var b strings.Builder
			require.NoError(t, xml.EscapeText(&b, []byte(s)))
			s = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>a</key><string>` + b.String() + `</string></dict></plist>`
		}
		return s
	}

	rows, err := Flatten(chain(MaxNestedPlists), WithNestedPlist())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, strings.Repeat("a/", MaxNestedPlists-1)+"a", strings.Join(rows[0].Path, "/"))
	require.Equal(t, "x", rows[0].Value)

	rows, err = Flatten(chain(MaxNestedPlists+1), WithNestedPlist())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Len(t, rows[0].Path, MaxNestedPlists)
	require.Equal(t, chain(1), rows[0].Value)
}
