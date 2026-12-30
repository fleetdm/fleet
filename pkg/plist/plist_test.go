package plist

import (
	"bytes"
	"encoding/binary"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/docker/go-units"
	"github.com/stretchr/testify/require"
)

// bplist builds a binary plist from encoded objects, using 2-byte refs and
// 4-byte offsets; the last object is the root.
func bplist(objs ...[]byte) []byte {
	var b bytes.Buffer
	b.WriteString("bplist00")
	offs := make([]uint32, len(objs))
	for i, o := range objs {
		offs[i] = uint32(b.Len()) //nolint:gosec // test sizes are small
		b.Write(o)
	}
	table := b.Len()
	for _, o := range offs {
		_ = binary.Write(&b, binary.BigEndian, o)
	}
	b.Write(make([]byte, 6))
	b.WriteByte(4) // offset size
	b.WriteByte(2) // ref size
	_ = binary.Write(&b, binary.BigEndian, uint64(len(objs)))
	_ = binary.Write(&b, binary.BigEndian, uint64(len(objs)-1)) //nolint:gosec // test sizes are small
	_ = binary.Write(&b, binary.BigEndian, uint64(table))       //nolint:gosec // test sizes are small
	return b.Bytes()
}

func count(hi byte, n int) []byte {
	if n < 15 {
		return []byte{hi<<4 | byte(n)} //nolint:gosec // test sizes are small
	}
	return []byte{hi<<4 | 0xf, 0x11, byte(n >> 8), byte(n)} //nolint:gosec // test sizes are small
}

// binary string
func bstr(s string) []byte { return append(count(0x5, len(s)), s...) }

// binary array
func barr(refs ...int) []byte {
	o := count(0xa, len(refs))
	for _, r := range refs {
		o = append(o, byte(r>>8), byte(r)) //nolint:gosec // test sizes are small
	}
	return o
}

// binary dict
func bdict(kv ...int) []byte {
	o := count(0xd, len(kv)/2)
	for i := 0; i < len(kv); i += 2 {
		o = append(o, byte(kv[i]>>8), byte(kv[i])) //nolint:gosec // test sizes are small
	}
	for i := 1; i < len(kv); i += 2 {
		o = append(o, byte(kv[i]>>8), byte(kv[i])) //nolint:gosec // test sizes are small
	}
	return o
}

// shared builds levels of arrays, each holding refs references to the one
// below, over a leaf: the leaf is reached refs^levels times.
func shared(leaf []byte, refs, levels int) []byte {
	objs := [][]byte{leaf}
	for i := 1; i <= levels; i++ {
		r := make([]int, refs)
		for j := range r {
			r[j] = i - 1
		}
		objs = append(objs, barr(r...))
	}
	return bplist(objs...)
}

func nested(levels int) []byte {
	objs := [][]byte{barr()}
	for i := 1; i < levels; i++ {
		objs = append(objs, barr(i-1))
	}
	return bplist(objs...)
}

func xmlPlist(body string) []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8"?><plist version="1.0">` + body + `</plist>`)
}

var enroll = Limits{MaxDepth: 16, MaxNodes: 65_536, MaxBytes: units.MiB}

func TestUnmarshalDecodes(t *testing.T) {
	t.Parallel()
	type info struct{ UDID, Serial string }
	for name, data := range map[string][]byte{
		"binary": bplist(bstr("UDID"), bstr("Serial"), bstr("u-1"), bstr("s-1"), bdict(0, 2, 1, 3)),
		"xml":    xmlPlist(`<dict><key>UDID</key><string>u-1</string><key>Serial</key><string>s-1</string></dict>`),
	} {
		var v info
		require.NoError(t, Unmarshal(data, &v, enroll), name)
		require.Equal(t, info{"u-1", "s-1"}, v, name)
	}
}

func TestUnmarshalDepth(t *testing.T) {
	t.Parallel()
	var v any
	require.NoError(t, Unmarshal(nested(16), &v, enroll))
	require.ErrorContains(t, Unmarshal(nested(17), &v, enroll), "nesting deeper than 16")

	x := func(n int) []byte { return xmlPlist(strings.Repeat("<array>", n) + strings.Repeat("</array>", n)) }
	require.NoError(t, Unmarshal(x(16), &v, enroll))
	require.ErrorContains(t, Unmarshal(x(17), &v, enroll), "nesting deeper than 16")

	cycle := bplist(barr(1), barr(0))
	require.ErrorContains(t, Unmarshal(cycle, &v, enroll), "nesting deeper than 16")
}

func TestUnmarshalNodes(t *testing.T) {
	t.Parallel()
	l := Limits{MaxDepth: 64, MaxNodes: 100, MaxBytes: units.MiB}
	var v any
	x := func(n int) []byte { return xmlPlist("<array>" + strings.Repeat("<true/>", n-1) + "</array>") }
	require.NoError(t, Unmarshal(x(100), &v, l))
	require.ErrorContains(t, Unmarshal(x(101), &v, l), "more than 100 nodes")

	keys := xmlPlist("<dict>" + strings.Repeat("<key>k</key><true/>", 50) + "</dict>")
	require.ErrorContains(t, Unmarshal(keys, &v, l), "more than 100 nodes")
}

// Small binary plists that reference shared objects.
func TestUnmarshalSharedReferenceLimits(t *testing.T) {
	for name, tc := range map[string]struct {
		data []byte
		err  string
	}{
		"depth": {shared([]byte{0x09}, 2, 40), "nesting deeper than 16"},
		"nodes": {shared([]byte{0x09}, 2, 16), "more than 65536 nodes"},
		"bytes": {shared(bstr(strings.Repeat("A", 9000)), 4, 7), "more than 1048576 bytes"},
	} {
		var m0, m1 runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m0)
		var v any
		err := Unmarshal(tc.data, &v, enroll)
		runtime.ReadMemStats(&m1)
		require.ErrorContains(t, err, tc.err, name)
		require.Less(t, m1.TotalAlloc-m0.TotalAlloc, uint64(units.MiB), name)
	}
}

func TestUnmarshalMalformedBinary(t *testing.T) {
	t.Parallel()
	// Rejected before the decoder allocates the declared 32 KiB.
	require.ErrorIs(t, Unmarshal(bplist(append([]byte{0x2f}, make([]byte, 1<<15)...)), new(any), enroll), errMalformed)
	good := bplist(bstr("a"), barr(0))
	var v any
	require.NoError(t, Unmarshal(good, &v, enroll))
	for name, data := range map[string][]byte{
		"short":       []byte("bplist00"),
		"bad ref":     bplist(barr(5)),
		"huge count":  bplist(append([]byte{0xdf, 0x13}, bytes.Repeat([]byte{0xff}, 8)...)),
		"truncated":   bplist([]byte{0xaf, 0x13}),
		"string size": bplist(bstr("a")[:1], []byte{0x5f, 0x13, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}),
	} {
		require.Error(t, Unmarshal(data, &v, enroll), name)
	}
}

func TestBudgetSpentAcrossDecodes(t *testing.T) {
	t.Parallel()
	five := bplist(barr(), barr(0, 0, 0, 0)) // 5 nodes
	b := Budget{Limits{MaxDepth: 4, MaxNodes: 12, MaxBytes: units.MiB}}
	var v any
	require.NoError(t, b.Unmarshal(five, &v))
	require.NoError(t, b.Unmarshal(five, &v))
	require.Equal(t, 2, b.MaxNodes)
	require.False(t, b.Spent())

	// A failed decode spends what it walked.
	require.ErrorContains(t, b.Unmarshal(five, &v), "more than 2 nodes")
	require.True(t, b.Spent())

	// XML spends its length in bytes.
	x := xmlPlist("<true/>")
	b = Budget{Limits{MaxDepth: 4, MaxNodes: 10, MaxBytes: uint64(len(x))}}
	require.NoError(t, b.Unmarshal(x, &v))
	require.True(t, b.Spent())
	require.ErrorContains(t, b.Unmarshal(x, &v), "more than 0 bytes")
}

// Binary data after a prefix is decoded as XML by micromdm too, so the check
// must not wave it through as binary.
func TestUnmarshalPrefixedBinary(t *testing.T) {
	t.Parallel()
	data := append([]byte("xx"), shared(bstr(strings.Repeat("A", 9000)), 4, 7)...)
	b := Budget{enroll}
	var v any
	require.Error(t, b.Unmarshal(data, &v))
	require.Equal(t, enroll.MaxBytes-uint64(len(data)), b.MaxBytes)
}

// The decoder builds a table entry for every object, even unreferenced ones.
func TestUnmarshalUnreferencedObjects(t *testing.T) { //nolint:paralleltest // measures process-wide allocations
	objs := make([][]byte, 1_000_000)
	for i := range objs {
		objs[i] = []byte{0x09}
	}
	data := bplist(objs...) // root is the last object, a bool

	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	b := Budget{DefaultLimits}
	var v any
	err := b.Unmarshal(data, &v)
	runtime.ReadMemStats(&m1)
	require.ErrorContains(t, err, "more than 262144 nodes")
	require.True(t, b.Spent())
	require.Less(t, m1.TotalAlloc-m0.TotalAlloc, uint64(units.MiB))

	// Every object counts, even within the limit.
	b = Budget{DefaultLimits}
	require.NoError(t, b.Unmarshal(bplist(objs[:1000]...), &v))
	require.Equal(t, DefaultLimits.MaxNodes-1000, b.MaxNodes)
}

func TestLimitErrorsWrapErrLimit(t *testing.T) {
	t.Parallel()
	var v any
	for name, data := range map[string][]byte{
		"binary depth":   nested(17),
		"binary nodes":   shared([]byte{0x09}, 2, 16),
		"binary bytes":   shared(bstr(strings.Repeat("A", 9000)), 4, 7),
		"binary objects": bplist(slices.Repeat([][]byte{{0x09}}, 70_000)...),
		"xml depth":      xmlPlist(strings.Repeat("<array>", 17) + strings.Repeat("</array>", 17)),
		"xml nodes":      xmlPlist("<array>" + strings.Repeat("<true/>", 70_000) + "</array>"),
		"xml bytes":      xmlPlist(strings.Repeat(" ", int(units.MiB))),
	} {
		require.ErrorIs(t, Unmarshal(data, &v, enroll), ErrLimit, name)
	}
	require.NotErrorIs(t, Unmarshal(bplist(barr(5)), &v, enroll), ErrLimit)
}
