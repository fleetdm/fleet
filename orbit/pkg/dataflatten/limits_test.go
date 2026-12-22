package dataflatten

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/docker/go-units"
	"github.com/fleetdm/fleet/v4/pkg/plist"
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

	_, err = ReadFileLimited(t.TempDir(), 5)
	require.ErrorContains(t, err, "is not a regular file")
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

// Flatten's cost must not scale with path length per node: every row under a
// long key would otherwise copy that key again.
func TestFlattenCostIndependentOfPathLength(t *testing.T) { //nolint:paralleltest // measures process-wide allocations
	data := []byte(`{"` + strings.Repeat("k", 1<<20) + `":[` + strings.Repeat("1,", 999) + `1]}`)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	rows, err := Json(data)
	runtime.ReadMemStats(&after)

	require.NoError(t, err)
	require.Len(t, rows, 1000)
	require.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(64<<20))
}

func TestJSONNodeLimit(t *testing.T) {
	t.Parallel()
	// An array of n values is n+1 nodes; a stream (JSONL) of n values is n.
	array := func(n int) []byte { return []byte("[" + strings.Repeat("1,", n-1) + "1]") }
	stream := func(n int) []byte { return []byte(strings.Repeat("1\n", n)) }

	require.NoError(t, checkJSON(array(MaxJSONNodes-1)))
	_, err := Json(array(MaxJSONNodes))
	require.ErrorContains(t, err, "json exceeds maximum of")

	require.NoError(t, checkJSON(stream(MaxJSONNodes)))
	path := filepath.Join(t.TempDir(), "a.jsonl")
	require.NoError(t, os.WriteFile(path, stream(MaxJSONNodes+1), 0o600))
	_, err = JsonlFile(path)
	require.ErrorContains(t, err, "json exceeds maximum of")

	// Object keys count as nodes: {"a":1} is 3.
	require.NoError(t, checkJSON([]byte(`{"a":1}`)))

	// Syntax errors are still reported by the decoder.
	_, err = Json([]byte("[1,"))
	require.ErrorContains(t, err, "unmarshalling json")
}

func TestINILineLimit(t *testing.T) {
	t.Parallel()
	lines := func(n int) string { return "[s]\n" + strings.Repeat("a=1\n", n-1) }

	_, err := Ini([]byte(lines(MaxINILines)))
	require.NoError(t, err)

	_, err = Ini([]byte(lines(MaxINILines) + "b=2")) // last line without a newline
	require.ErrorContains(t, err, "ini exceeds maximum of")

	_, err = Ini([]byte(lines(MaxINILines + 1)))
	require.ErrorContains(t, err, "ini exceeds maximum of")
}

// sharedArrayPlist is a binary plist whose root array holds n references to
// one object.
func sharedArrayPlist(object []byte, n int) []byte {
	var b bytes.Buffer
	b.WriteString("bplist00")
	b.Write(object)
	arr := b.Len()
	b.Write([]byte{0xaf, 0x11, byte(n >> 8), byte(n)}) //nolint:gosec // test sizes are small
	b.Write(bytes.Repeat([]byte{0, 0}, n))
	table := b.Len()
	_ = binary.Write(&b, binary.BigEndian, uint32(8))
	_ = binary.Write(&b, binary.BigEndian, uint32(arr)) //nolint:gosec // test sizes are small
	b.Write([]byte{0, 0, 0, 0, 0, 0, 4, 2})
	_ = binary.Write(&b, binary.BigEndian, uint64(2))
	_ = binary.Write(&b, binary.BigEndian, uint64(1))
	_ = binary.Write(&b, binary.BigEndian, uint64(table)) //nolint:gosec // test sizes are small
	return b.Bytes()
}

func TestFlattenRowLimit(t *testing.T) {
	t.Parallel()
	// Callers such as ioreg flatten decoded data directly.
	values := make([]any, MaxFlattenRows+1)
	for i := range values {
		values[i] = true
	}
	_, err := Flatten(values)
	require.ErrorContains(t, err, "exceeds maximum of 1000000 rows")

	rows, err := Flatten(values[:MaxFlattenRows])
	require.NoError(t, err)
	require.Len(t, rows, MaxFlattenRows)
}

func dataObject(b []byte) []byte {
	n := len(b)
	return append([]byte{0x4f, 0x12, byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}, b...) //nolint:gosec // test sizes are small
}

// Nested plists share one budget, however many times a plist is referenced.
func TestNestedPlistSharedBudget(t *testing.T) { //nolint:paralleltest // measures process-wide allocations
	big := sharedArrayPlist(dataObject(bytes.Repeat([]byte("A"), 32*1024)), 1024) // 32 MiB of values
	wide := sharedArrayPlist([]byte{0xa0}, 60_000)                                // 60k nodes, no rows

	for name, inner := range map[string][]byte{"bytes": big, "nodes": wide} {
		_, err := Plist(sharedArrayPlist(dataObject(inner), 1), WithNestedPlist())
		require.NoError(t, err, name)

		var m0, m1 runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m0)
		_, err = Plist(sharedArrayPlist(dataObject(inner), 64), WithNestedPlist())
		runtime.ReadMemStats(&m1)
		require.ErrorContains(t, err, "nested plists exceed shared limits", name)
		require.Less(t, m1.TotalAlloc-m0.TotalAlloc, uint64(128*units.MiB), name)
	}
}

func TestLimitErrorsWrapErrLimit(t *testing.T) {
	t.Parallel()
	big := filepath.Join(t.TempDir(), "big")
	f, err := os.Create(big)
	require.NoError(t, err)
	require.NoError(t, f.Truncate(MaxFileSize+1))
	require.NoError(t, f.Close())

	deep := strings.Repeat("[", MaxFlattenDepth+1) + "1" + strings.Repeat("]", MaxFlattenDepth+1)
	rows := make([]any, MaxFlattenRows+1)
	for i := range rows {
		rows[i] = true
	}
	for name, fn := range map[string]func() error{
		"file size":     func() error { _, err := JsonFile(big); return err },
		"xml depth":     func() error { _, err := Xml([]byte(strings.Repeat("<a>", MaxXMLDepth+1))); return err },
		"xml elements":  func() error { _, err := Xml([]byte("<r>" + strings.Repeat("<a/>", MaxXMLNodes) + "</r>")); return err },
		"json nodes":    func() error { _, err := Json([]byte("[" + strings.Repeat("1,", MaxJSONNodes) + "1]")); return err },
		"ini lines":     func() error { _, err := Ini([]byte(strings.Repeat("a=1\n", MaxINILines+1))); return err },
		"flatten depth": func() error { _, err := Json([]byte(deep)); return err },
		"json depth": func() error {
			_, err := Json([]byte(strings.Repeat("[", 10_001) + strings.Repeat("]", 10_001)))
			return err
		},
		"jsonl depth": func() error {
			p := filepath.Join(t.TempDir(), "deep.jsonl")
			require.NoError(t, os.WriteFile(p, []byte(strings.Repeat("[", 10_001)+strings.Repeat("]", 10_001)), 0o600))
			_, err := JsonlFile(p)
			return err
		},
		"flatten rows": func() error { _, err := Flatten(rows); return err },
		"plist decode": func() error {
			_, err := Plist([]byte(`<plist version="1.0"><array>` + strings.Repeat("<true/>", plist.DefaultLimits.MaxNodes) + `</array></plist>`))
			return err
		},
		"nested plist budget": func() error {
			inner := sharedArrayPlist([]byte{0xa0}, 60_000)
			_, err := Plist(sharedArrayPlist(dataObject(inner), 64), WithNestedPlist())
			return err
		},
	} {
		require.ErrorIs(t, fn(), ErrLimit, name)
	}
}

func TestPlistDecodeLimits(t *testing.T) {
	t.Parallel()
	wide := `<plist version="1.0"><array>` + strings.Repeat("<true/>", plist.DefaultLimits.MaxNodes) + `</array></plist>`
	_, err := Plist([]byte(wide))
	require.ErrorContains(t, err, "more than 262144 nodes")

	// A nested plist over the limits stays a string.
	deep := func(n int) string {
		return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">` + strings.Repeat("<array>", n) + "<string>x</string>" + strings.Repeat("</array>", n) + `</plist>`
	}
	rows, err := Flatten(map[string]any{"a": deep(plist.DefaultLimits.MaxDepth)}, WithNestedPlist())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "x", rows[0].Value)

	rows, err = Flatten(map[string]any{"a": deep(plist.DefaultLimits.MaxDepth + 1)}, WithNestedPlist())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, deep(plist.DefaultLimits.MaxDepth+1), rows[0].Value)
}
