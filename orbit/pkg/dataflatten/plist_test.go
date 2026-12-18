// based on github.com/kolide/launcher/pkg/osquery/tables
package dataflatten

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestPlist is testing a very simple plist case. Most of the more complex testing is in the spec files.
func TestPlist(t *testing.T) {
	t.Parallel()

	var tests = []flattenTestCase{
		{
			in: `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><array><string>a</string><string>b</string></array></plist>`,
			out: []Row{
				{Path: []string{"0"}, Value: "a"},
				{Path: []string{"1"}, Value: "b"},
			},
		},
		{
			in:  `<?xml version="1.0" encoding="UTF-8"?>`,
			err: true,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.comment, func(t *testing.T) {
			t.Parallel()

			actual, err := Plist([]byte(tt.in))
			testFlattenCase(t, tt, actual, err)
		})
	}
}

func TestNestedPlists(t *testing.T) {
	t.Parallel()

	var tests = []flattenTestCase{
		{
			options: []FlattenOpts{WithNestedPlist()},
			comment: "expand nested",
			out: []Row{
				{Path: []string{"inbinary", "astring"}, Value: "hello"},
				{Path: []string{"inbinary", "arr", "0"}, Value: "one"},
				{Path: []string{"inbinary", "arr", "1"}, Value: "two"},
				{Path: []string{"inxml", "arr", "0"}, Value: "one"},
				{Path: []string{"inxml", "arr", "1"}, Value: "two"},
				{Path: []string{"inxml", "astring"}, Value: "hello"},
			},
		},
		{
			comment: "nested and queried",
			options: []FlattenOpts{WithNestedPlist(), WithQuery([]string{"*", "arr", "0"})},
			out: []Row{
				{Path: []string{"inbinary", "arr", "0"}, Value: "one"},
				{Path: []string{"inxml", "arr", "0"}, Value: "one"},
			},
		},
		{
			comment: "not expanded",
			out: []Row{
				{Path: []string{"inbinary"}, Value: "YnBsaXN0MDDSAQIDBlNhcnJXYXN0cmluZ6IEBVNvbmVTdHdvVWhlbGxvCA0RGRwgJAAAAAAAAAEBAAAAAAAAAAcAAAAAAAAAAAAAAAAAAAAq"},
				{Path: []string{"inxml"}, Value: "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n<plist version=\"1.0\">\n<dict>\n\t<key>arr</key>\n\t<array>\n\t\t<string>one</string>\n\t\t<string>two</string>\n\t</array>\n\t<key>astring</key>\n\t<string>hello</string>\n</dict>\n</plist>"},
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.comment, func(t *testing.T) {
			t.Parallel()

			for _, f := range []string{"nested.xml", "nested.plist"} {
				actual, err := PlistFile(filepath.Join("testdata", "nested", f), tt.options...)
				testFlattenCase(t, tt, actual, err)
			}
		})
	}
}

func TestPlistValueTypes(t *testing.T) {
	t.Parallel()

	xmlPlist := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
	<key>date</key><date>2026-01-02T03:04:05Z</date>
	<key>real</key><real>1.5</real>
	<key>int</key><integer>-5</integer>
	<key>data</key><data>aGk=</data>
	<key>bool</key><true/>
</dict></plist>`)
	rows, err := Plist(xmlPlist)
	require.NoError(t, err)
	got := map[string]string{}
	for _, r := range rows {
		got[r.StringPath("/")] = r.Value
	}
	require.Equal(t, map[string]string{
		"date": "1767323045", "real": "1.5", "int": "-5", "data": "hi", "bool": "true",
	}, got)

	// Binary plist {"a": UID(7)}; UIDs come from NSKeyedArchiver plists.
	uidPlist := []byte("bplist00" +
		"\xd1\x01\x02" + // obj 0: dict, key ref 1, value ref 2
		"\x51a" + // obj 1: "a"
		"\x80\x07" + // obj 2: UID 7
		"\x08\x0b\x0d" + // offset table
		"\x00\x00\x00\x00\x00\x00\x01\x01" + // trailer: offset size 1, ref size 1
		"\x00\x00\x00\x00\x00\x00\x00\x03" + // 3 objects
		"\x00\x00\x00\x00\x00\x00\x00\x00" + // root object 0
		"\x00\x00\x00\x00\x00\x00\x00\x0f") // offset table at 15
	rows, err = Plist(uidPlist)
	require.NoError(t, err)
	require.Equal(t, []Row{{Path: []string{"a"}, Value: "7"}}, rows)
}
