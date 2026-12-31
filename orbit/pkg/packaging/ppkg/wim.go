package ppkg

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // the WIM format identifies file data by SHA-1
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
)

// The WIM layout follows Microsoft's WIM format and what Windows Configuration Designer writes, without compression: a header,
// the file data, one metadata resource holding the directory tree, the table of resources, and the image's XML.
const (
	wimHeaderSize = 208
	wimVersion    = 0x10d00
	// wimFlagRPFix is set by Windows Configuration Designer and wimlib alike.
	wimFlagRPFix = 0x80
	// resourceFlagMetadata marks the directory tree, and also the resource table and the XML in the header.
	resourceFlagMetadata = 0x02
	resourceEntrySize    = 50
	dentryFixedSize      = 102
	attrDirectory        = 0x10
	attrArchive          = 0x20
	securityDataSize     = 8
	// maxNameLength is NTFS's limit, in UTF-16 code units.
	maxNameLength = 255
)

type wimFile struct {
	// path is slash-separated, relative to the image's root.
	path string
	data []byte
}

type property struct{ name, value string }

type dentry struct {
	name     string
	isDir    bool
	children []*dentry
	data     []byte
	hash     [20]byte
	// childrenOffset is where the directory's children start in the metadata resource.
	childrenOffset uint64
}

type resource struct {
	data   []byte
	hash   [20]byte
	refs   uint32
	offset uint64
	flags  byte
}

// writeWIM writes a one-image, uncompressed WIM holding files. props are the image's XML properties, written in order before
// the counts.
func writeWIM(w io.Writer, files []wimFile, props []property, now time.Time, guid [16]byte) error {
	root, ordered, err := dentryTree(files)
	if err != nil {
		return err
	}
	ft := filetime(now)

	pos := uint64(wimHeaderSize)
	var fileResources []*resource
	byHash := map[[20]byte]*resource{}
	var totalBytes uint64
	for _, f := range ordered {
		totalBytes += size(f.data)
		if len(f.data) == 0 {
			continue
		}
		f.hash = sha1.Sum(f.data) //nolint:gosec // see the import
		if r, ok := byHash[f.hash]; ok {
			r.refs++
			continue
		}
		r := &resource{data: f.data, hash: f.hash, refs: 1, offset: pos}
		byHash[f.hash] = r
		fileResources = append(fileResources, r)
		pos += size(f.data)
	}

	meta := metadataResource(root, ft)
	metaHash := sha1.Sum(meta) //nolint:gosec // see the import
	metaResource := &resource{data: meta, hash: metaHash, refs: 1, offset: pos, flags: resourceFlagMetadata}
	pos += size(meta)

	resources := append([]*resource{metaResource}, fileResources...)
	table := make([]byte, resourceEntrySize*len(resources))
	for i, r := range resources {
		e := table[resourceEntrySize*i:]
		putResourceHeader(e, size(r.data), r.offset, r.flags)
		binary.LittleEndian.PutUint16(e[24:], 1) // part number
		binary.LittleEndian.PutUint32(e[26:], r.refs)
		copy(e[30:50], r.hash[:])
	}
	tableOffset := pos
	pos += size(table)

	dirs, fileCount := count(root)
	xmlData, err := imageXML(pos, props, dirs-1, fileCount, totalBytes, ft)
	if err != nil {
		return err
	}

	h := make([]byte, wimHeaderSize)
	copy(h[0:8], "MSWIM\x00\x00\x00")
	binary.LittleEndian.PutUint32(h[8:], wimHeaderSize)
	binary.LittleEndian.PutUint32(h[12:], wimVersion)
	binary.LittleEndian.PutUint32(h[16:], wimFlagRPFix)
	// 20: chunk size, 0 without compression.
	copy(h[24:40], guid[:])
	binary.LittleEndian.PutUint16(h[40:], 1) // part number
	binary.LittleEndian.PutUint16(h[42:], 1) // total parts
	binary.LittleEndian.PutUint32(h[44:], 1) // image count
	putResourceHeader(h[48:], size(table), tableOffset, resourceFlagMetadata)
	putResourceHeader(h[72:], size(xmlData), pos, resourceFlagMetadata)
	// 96: boot metadata, 120: boot index, 124: integrity table, 148: unused. All zero.

	parts := [][]byte{h}
	for _, r := range fileResources {
		parts = append(parts, r.data)
	}
	parts = append(parts, meta, table, xmlData)
	for _, p := range parts {
		if _, err := w.Write(p); err != nil {
			return err
		}
	}
	return nil
}

func size(b []byte) uint64 {
	return uint64(len(b)) //nolint:gosec // a length is never negative
}

// putResourceHeader writes a resource header: the size in 7 bytes and the flags in the 8th, the offset, then the original
// size, which is the same without compression.
func putResourceHeader(b []byte, size, offset uint64, flags byte) {
	binary.LittleEndian.PutUint64(b[0:], size|uint64(flags)<<56)
	binary.LittleEndian.PutUint64(b[8:], offset)
	binary.LittleEndian.PutUint64(b[16:], size)
}

// dentryTree returns the directory tree of files, each directory's children sorted like NTFS sorts them, and the files in
// the order their data is written.
func dentryTree(files []wimFile) (*dentry, []*dentry, error) {
	root := &dentry{isDir: true}
	var ordered []*dentry
	for _, f := range files {
		parts := strings.Split(f.path, "/")
		dir := root
		for i, name := range parts {
			if name == "" || len(utf16.Encode([]rune(name))) > maxNameLength {
				return nil, nil, fmt.Errorf("invalid path %q", f.path)
			}
			var child *dentry
			for _, c := range dir.children {
				if strings.EqualFold(c.name, name) {
					child = c
					break
				}
			}
			last := i == len(parts)-1
			switch {
			case child != nil && (last || !child.isDir):
				return nil, nil, fmt.Errorf("duplicate path %q", f.path)
			case child == nil:
				child = &dentry{name: name, isDir: !last}
				if last {
					child.data = f.data
				}
				dir.children = append(dir.children, child)
			}
			dir = child
		}
	}
	var walk func(d *dentry)
	walk = func(d *dentry) {
		slices.SortFunc(d.children, func(a, b *dentry) int {
			return strings.Compare(strings.ToUpper(a.name), strings.ToUpper(b.name))
		})
		for _, c := range d.children {
			if c.isDir {
				walk(c)
			} else {
				ordered = append(ordered, c)
			}
		}
	}
	walk(root)
	return root, ordered, nil
}

func count(d *dentry) (dirs, files int) {
	if !d.isDir {
		return 0, 1
	}
	dirs = 1
	for _, c := range d.children {
		cd, cf := count(c)
		dirs, files = dirs+cd, files+cf
	}
	return dirs, files
}

func dentryLen(d *dentry, isRoot bool) uint64 {
	n := uint64(dentryFixedSize)
	if !isRoot {
		n += size(utf16le(d.name)) + 2
	}
	return (n + 7) &^ 7
}

// metadataResource returns the image's metadata: empty security data, the root's entry and an end marker, then each
// directory's children and an end marker, breadth first.
func metadataResource(root *dentry, ft uint64) []byte {
	off := securityDataSize + dentryLen(root, true) + 8
	var dirs []*dentry
	queue := []*dentry{root}
	for len(queue) > 0 {
		d := queue[0]
		queue = queue[1:]
		d.childrenOffset = off
		dirs = append(dirs, d)
		for _, c := range d.children {
			off += dentryLen(c, false)
			if c.isDir {
				queue = append(queue, c)
			}
		}
		off += 8
	}

	var buf bytes.Buffer
	sec := make([]byte, securityDataSize)
	binary.LittleEndian.PutUint32(sec, securityDataSize) // total length, no security descriptors
	buf.Write(sec)
	writeDentry(&buf, root, true, ft)
	buf.Write(make([]byte, 8))
	for _, d := range dirs {
		for _, c := range d.children {
			writeDentry(&buf, c, false, ft)
		}
		buf.Write(make([]byte, 8))
	}
	return buf.Bytes()
}

func writeDentry(buf *bytes.Buffer, d *dentry, isRoot bool, ft uint64) {
	b := make([]byte, dentryLen(d, isRoot))
	binary.LittleEndian.PutUint64(b[0:], size(b))
	if d.isDir {
		binary.LittleEndian.PutUint32(b[8:], attrDirectory)
		binary.LittleEndian.PutUint64(b[16:], d.childrenOffset)
	} else {
		binary.LittleEndian.PutUint32(b[8:], attrArchive)
		copy(b[64:84], d.hash[:])
	}
	binary.LittleEndian.PutUint32(b[12:], 0xFFFFFFFF) // no security descriptor
	binary.LittleEndian.PutUint64(b[40:], ft)         // created
	binary.LittleEndian.PutUint64(b[48:], ft)         // last accessed
	binary.LittleEndian.PutUint64(b[56:], ft)         // last written
	// 84: reparse point and hard link fields, 96: extra streams, 98: short name length. All zero.
	if !isRoot {
		name := utf16le(d.name)
		binary.LittleEndian.PutUint16(b[100:], uint16(len(name))) //nolint:gosec // dentryTree caps names at maxNameLength
		copy(b[dentryFixedSize:], name)
	}
	buf.Write(b)
}

// imageXML returns the WIM's XML data, UTF-16LE with a byte order mark. xmlOffset is where it starts, which Windows'
// tools record as the WIM's total bytes.
func imageXML(xmlOffset uint64, props []property, dirs, files int, totalBytes uint64, ft uint64) ([]byte, error) {
	var b strings.Builder
	fmt.Fprintf(&b, `<WIM><TOTALBYTES>%d</TOTALBYTES><IMAGE INDEX="1">`, xmlOffset)
	for _, p := range props {
		b.WriteString("<" + p.name + ">")
		if err := xml.EscapeText(&b, []byte(p.value)); err != nil {
			return nil, err
		}
		b.WriteString("</" + p.name + ">")
	}
	t := fmt.Sprintf("<HIGHPART>0x%08X</HIGHPART><LOWPART>0x%08X</LOWPART>", ft>>32, ft&0xFFFFFFFF)
	fmt.Fprintf(&b, "<DIRCOUNT>%d</DIRCOUNT><FILECOUNT>%d</FILECOUNT><TOTALBYTES>%d</TOTALBYTES><HARDLINKBYTES>0</HARDLINKBYTES>"+
		"<CREATIONTIME>%s</CREATIONTIME><LASTMODIFICATIONTIME>%s</LASTMODIFICATIONTIME><WIMBOOT>0</WIMBOOT></IMAGE></WIM>",
		dirs, files, totalBytes, t, t)
	return append([]byte{0xFF, 0xFE}, utf16le(b.String())...), nil
}

func utf16le(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[2*i:], c)
	}
	return b
}

// filetime returns t as a Windows FILETIME: 100-nanosecond intervals since 1601.
func filetime(t time.Time) uint64 {
	return uint64(t.UnixNano()/100) + 116444736000000000
}
