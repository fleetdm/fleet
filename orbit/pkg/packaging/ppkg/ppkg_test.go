package ppkg

import (
	"bytes"
	"cmp"
	"crypto/sha1" //nolint:gosec // the WIM format's hash
	"encoding/binary"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testdata/tree holds the XML files of a one-command package with this ID and MSI, from a generator whose output matched
// packages written by Windows Configuration Designer. The MSI's hash has a "/", which the command's folder name swaps for ".".
const (
	testPackageID   = "3f2b8c1e-7d4a-4e5b-9c6f-1a2b3c4d5e6f"
	testMSIContents = "Not a real MSI 9\n"
	testMSIPath     = "DataAsset/2/0_NaJKzTAenc9bt31bDid+BF.yWxRKJr3KV5RVrW8VjY0=/" + msiName
)

func testMSI() []byte { return []byte(testMSIContents) }

func TestMSITree(t *testing.T) {
	want := map[string][]byte{testMSIPath: testMSI()}
	tree := os.DirFS(filepath.Join("testdata", "tree"))
	require.NoError(t, fs.WalkDir(tree, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		want[path], err = fs.ReadFile(tree, path)
		return err
	}))

	got := map[string][]byte{}
	for _, f := range msiTree(testMSI(), testPackageID) {
		got[f.path] = f.data
	}
	require.Len(t, got, len(want))
	for path, b := range want {
		assert.Equal(t, string(b), string(got[path]), path)
	}
}

func TestWriteWIM(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	guid := [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	var buf bytes.Buffer
	require.NoError(t, write(&buf, testMSI(), testPackageID, now, guid))
	b := buf.Bytes()

	// What Windows' provisioning engine accepted on devices: no compression, RP_FIX, a chunk size of 0, one image.
	require.Equal(t, "MSWIM\x00\x00\x00", string(b[0:8]))
	le := binary.LittleEndian
	assert.EqualValues(t, wimHeaderSize, le.Uint32(b[8:]))
	assert.EqualValues(t, wimVersion, le.Uint32(b[12:]))
	assert.EqualValues(t, wimFlagRPFix, le.Uint32(b[16:]))
	assert.Zero(t, le.Uint32(b[20:]))
	assert.Equal(t, guid[:], b[24:40])
	assert.EqualValues(t, 1, le.Uint16(b[40:]))
	assert.EqualValues(t, 1, le.Uint16(b[42:]))
	assert.EqualValues(t, 1, le.Uint32(b[44:]))
	assert.Equal(t, make([]byte, wimHeaderSize-96), b[96:wimHeaderSize], "no boot metadata or integrity table")

	resource := func(off uint64) (size, offset uint64, flags byte) {
		v := le.Uint64(b[off:])
		return v & (1<<56 - 1), le.Uint64(b[off+8:]), byte(v >> 56)
	}
	tableSize, tableOffset, tableFlags := resource(48)
	xmlSize, xmlOffset, xmlFlags := resource(72)
	assert.EqualValues(t, resourceFlagMetadata, tableFlags)
	assert.EqualValues(t, resourceFlagMetadata, xmlFlags)
	assert.Equal(t, tableOffset+tableSize, xmlOffset)
	assert.EqualValues(t, len(b), xmlOffset+xmlSize)

	// One metadata resource, then one resource per file: none of the files has the same contents.
	files := msiTree(testMSI(), testPackageID)
	require.EqualValues(t, resourceEntrySize*(1+len(files)), tableSize)
	_, _, metaFlags := resource(tableOffset)
	assert.EqualValues(t, resourceFlagMetadata, metaFlags)
	want := map[string]string{}
	for _, f := range files {
		want[f.path] = string(f.data)
	}
	assert.Equal(t, want, readWIM(t, b))

	x := wimXML(t, b)
	var total int
	for _, f := range files {
		total += len(f.data)
	}
	ft := "<HIGHPART>0x01DD96C2</HIGHPART><LOWPART>0xF6D5A000</LOWPART>"
	assert.Equal(t, "<WIM><TOTALBYTES>"+strconv.FormatUint(xmlOffset, 10)+`</TOTALBYTES><IMAGE INDEX="1"><NAME>Fleet zero-touch</NAME>`+
		"<DESCRIPTION></DESCRIPTION><NOTES>VERSION=10.0.26100.9457;Source=CLI;;TargetSkus=Invalid;EncryptPackage=False;"+
		"SignPackage=False;PackageID="+testPackageID+";</NOTES><AUTHOR></AUTHOR><VERSION>1.0</VERSION><ALTITUDE>5000</ALTITUDE>"+
		"<RESETCLEAR>0</RESETCLEAR><PACKAGEID>{"+testPackageID+"}</PACKAGEID><DIRCOUNT>9</DIRCOUNT><FILECOUNT>14</FILECOUNT>"+
		"<TOTALBYTES>"+strconv.Itoa(total)+"</TOTALBYTES><HARDLINKBYTES>0</HARDLINKBYTES><CREATIONTIME>"+ft+"</CREATIONTIME>"+
		"<LASTMODIFICATIONTIME>"+ft+"</LASTMODIFICATIONTIME><WIMBOOT>0</WIMBOOT></IMAGE></WIM>", x)
}

func TestWriteWIMSharedAndEmptyFiles(t *testing.T) {
	files := []wimFile{{path: "a/same", data: []byte("same")}, {path: "b/same", data: []byte("same")}, {path: "empty"}}
	var buf bytes.Buffer
	require.NoError(t, writeWIM(&buf, files, nil, time.Now(), [16]byte{}))
	b := buf.Bytes()
	assert.Equal(t, map[string]string{"a/same": "same", "b/same": "same", "empty": ""}, readWIM(t, b))
	assert.EqualValues(t, 2*resourceEntrySize, binary.LittleEndian.Uint64(b[48:])&(1<<56-1),
		"the metadata and one resource for both copies, none for the empty file")
}

func TestDentryTree(t *testing.T) {
	root, ordered, err := dentryTree([]wimFile{{path: "b/z"}, {path: "B/a"}, {path: "a"}})
	require.NoError(t, err)
	var names []string
	for _, f := range ordered {
		names = append(names, f.name)
	}
	assert.Equal(t, []string{"a", "a", "z"}, names, "children sorted case-insensitively, files depth first")
	require.Len(t, root.children, 2)
	assert.Equal(t, "b", root.children[1].name, "one directory for b and B")

	for _, files := range [][]wimFile{
		{{path: "a"}, {path: "A"}},
		{{path: "a/b"}, {path: "a"}},
		{{path: "a"}, {path: "a/b"}},
		{{path: "a//b"}},
		{{path: ""}},
	} {
		_, _, err := dentryTree(files)
		assert.Error(t, err, files)
	}
}

func TestWriteMSIInstaller(t *testing.T) {
	var first, second bytes.Buffer
	require.NoError(t, WriteMSIInstaller(&first, testMSI()))
	require.NoError(t, WriteMSIInstaller(&second, testMSI()))
	assert.Equal(t, testMSIContents, readWIM(t, first.Bytes())[testMSIPath])
	assert.NotEqual(t, first.Bytes()[24:40], second.Bytes()[24:40], "each package gets its own WIM GUID")
	id := regexp.MustCompile(`<PACKAGEID>([^<]+)</PACKAGEID>`)
	assert.NotEqual(t, id.FindStringSubmatch(wimXML(t, first.Bytes())), id.FindStringSubmatch(wimXML(t, second.Bytes())),
		"and its own package ID")
}

// wimXML returns the WIM's XML data, which ends the file.
func wimXML(t *testing.T, b []byte) string {
	le := binary.LittleEndian
	v := le.Uint64(b[72:])
	size, offset := v&(1<<56-1), le.Uint64(b[80:])
	require.Equal(t, []byte{0xFF, 0xFE}, b[offset:offset+2])
	u := make([]uint16, (size-2)/2)
	require.NoError(t, binary.Read(bytes.NewReader(b[offset+2:offset+size]), le, u))
	return string(utf16.Decode(u))
}

// readWIM reads b's resources and directory tree the way a WIM reader does, independently of the writer's constants, and
// returns its files. Resources must follow the header without gaps and match their hashes and reference counts, and the tree
// must hold only padded, sorted entries and end markers.
func readWIM(t *testing.T, b []byte) map[string]string {
	t.Helper()
	le := binary.LittleEndian
	reshdr := func(h []byte) (size, offset uint64, flags byte) {
		v := le.Uint64(h)
		size, offset, flags = v&(1<<56-1), le.Uint64(h[8:]), byte(v>>56)
		require.Equal(t, size, le.Uint64(h[16:]), "an uncompressed resource's original size is its size")
		require.LessOrEqual(t, offset+size, uint64(len(b)))
		return size, offset, flags
	}
	tableSize, tableOffset, _ := reshdr(b[48:])
	require.Zero(t, tableSize%50)

	type blob struct {
		data       []byte
		refs, used uint32
	}
	blobs := map[[20]byte]*blob{}
	var meta []byte
	var spans [][2]uint64
	for e := b[tableOffset : tableOffset+tableSize]; len(e) > 0; e = e[50:] {
		size, offset, flags := reshdr(e)
		data := b[offset : offset+size]
		hash := [20]byte(e[30:50])
		require.EqualValues(t, 1, le.Uint16(e[24:]), "part number")
		require.Equal(t, sha1.Sum(data), hash) //nolint:gosec // the WIM format's hash
		spans = append(spans, [2]uint64{offset, size})
		if flags&0x02 != 0 {
			require.Nil(t, meta, "one metadata resource")
			require.EqualValues(t, 1, le.Uint32(e[26:]))
			meta = data
			continue
		}
		require.NotContains(t, blobs, hash, "one resource per contents")
		blobs[hash] = &blob{data: data, refs: le.Uint32(e[26:])}
	}
	slices.SortFunc(spans, func(a, b [2]uint64) int { return cmp.Compare(a[0], b[0]) })
	next := uint64(208)
	for _, s := range spans {
		require.Equal(t, next, s[0], "resources follow each other")
		next += s[1]
	}
	require.Equal(t, tableOffset, next)

	require.NotNil(t, meta)
	require.EqualValues(t, 8, le.Uint32(meta), "security data without descriptors")
	files := map[string]string{}
	covered := uint64(8)
	var readDir func(off uint64, dir string)
	readDir = func(off uint64, dir string) {
		prev := ""
		for {
			require.LessOrEqual(t, off+8, uint64(len(meta)), "entry in %q past the metadata", dir)
			length := le.Uint64(meta[off:])
			if length == 0 {
				covered += 8
				return
			}
			require.LessOrEqual(t, off+length, uint64(len(meta)), "entry in %q past the metadata", dir)
			require.GreaterOrEqual(t, length, uint64(104), "entry in %q too short", dir)
			d := meta[off : off+length]
			nameLen := uint64(le.Uint16(d[100:]))
			require.Equal(t, (102+nameLen+2+7)&^7, length, "entries end with a null and are padded to 8 bytes")
			u := make([]uint16, nameLen/2)
			require.NoError(t, binary.Read(bytes.NewReader(d[102:102+nameLen]), le, u))
			name := string(utf16.Decode(u))
			require.Greater(t, strings.ToUpper(name), strings.ToUpper(prev), "children sorted")
			prev = name
			path := strings.TrimPrefix(dir+"/"+name, "/")
			switch le.Uint32(d[8:]) {
			case 0x10:
				readDir(le.Uint64(d[16:]), path)
			case 0x20:
				hash := [20]byte(d[64:84])
				if hash == ([20]byte{}) {
					files[path] = ""
					break
				}
				r := blobs[hash]
				require.NotNil(t, r, path)
				r.used++
				files[path] = string(r.data)
			default:
				require.Fail(t, "unexpected attributes", path)
			}
			covered += length
			off += length
		}
	}
	rootLen := le.Uint64(meta[8:])
	require.EqualValues(t, 104, rootLen)
	require.EqualValues(t, 0x10, le.Uint32(meta[8+8:]))
	require.Zero(t, le.Uint64(meta[8+rootLen:]), "end marker after the root")
	covered += rootLen + 8
	readDir(le.Uint64(meta[8+16:]), "")
	require.EqualValues(t, len(meta), covered, "nothing in the metadata but entries and end markers")
	for hash, r := range blobs {
		require.Equal(t, r.refs, r.used, "reference count of %x", hash)
	}
	return files
}
