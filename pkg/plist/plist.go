// Package plist decodes property lists with caller-chosen limits, checked
// before github.com/micromdm/plist builds anything.
package plist

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"

	"github.com/docker/go-units"
	"github.com/micromdm/plist"
)

// Limits bound a decode. Depth is container (array/dict) nesting. Nodes and
// bytes count every reference, because a binary plist can reference one
// object many times and the decoder builds a copy for each.
type Limits struct {
	MaxDepth int
	MaxNodes int
	MaxBytes uint64 // string and data payloads
}

var DefaultLimits = Limits{MaxDepth: 64, MaxNodes: 262_144, MaxBytes: 32 * units.MiB}

// Unmarshal is plist.Unmarshal, failing first if data exceeds l.
func Unmarshal(data []byte, v any, l Limits) error {
	b := Budget{l}
	return b.Unmarshal(data, v)
}

// Budget is Limits shared by several decodes: each spends the nodes and bytes
// its check counted, even when it fails.
type Budget struct{ Limits }

// Unmarshal is plist.Unmarshal, failing first if data exceeds what remains of b.
func (b *Budget) Unmarshal(data []byte, v any) error {
	var nodes int
	var n uint64
	var err error
	if bytes.HasPrefix(data, []byte("bplist0")) {
		nodes, n, err = checkBinary(data, b.Limits)
	} else {
		// XML can't share objects, so its payload is at most its length.
		n = uint64(len(data))
		if n > b.MaxBytes {
			err = fmt.Errorf("plist: more than %d bytes of strings and data: %w", b.MaxBytes, ErrLimit)
		} else {
			nodes, err = checkXML(data, b.Limits)
		}
	}
	b.MaxNodes -= nodes
	b.MaxBytes -= min(n, b.MaxBytes)
	if err != nil {
		return err
	}
	return plist.Unmarshal(data, v)
}

// Spent reports whether a decode can no longer fit in b.
func (b Budget) Spent() bool {
	return b.MaxNodes <= 0 || b.MaxBytes == 0
}

// ErrLimit is wrapped by every error for input over a Limits field.
var ErrLimit = errors.New("limit exceeded")

var errMalformed = errors.New("plist: malformed binary plist")

const (
	headerSize  = 8
	trailerSize = 32
)

type walker struct {
	data       []byte
	l          Limits
	offSize    uint64
	refSize    uint64
	numObjects uint64
	tableOff   uint64 // objects live in [headerSize, tableOff)
	nodes      int
	bytes      uint64
}

// checkBinary walks data against l, returning the nodes and bytes it counted.
func checkBinary(data []byte, l Limits) (int, uint64, error) {
	if len(data) < headerSize+trailerSize {
		return 0, 0, errMalformed
	}
	t := data[len(data)-trailerSize:]
	w := walker{
		data:       data,
		l:          l,
		offSize:    uint64(t[6]),
		refSize:    uint64(t[7]),
		numObjects: binary.BigEndian.Uint64(t[8:16]),
		tableOff:   binary.BigEndian.Uint64(t[24:32]),
	}
	root := binary.BigEndian.Uint64(t[16:24])
	end := uint64(len(data) - trailerSize) //nolint:gosec // dismiss G115, len is non-negative
	if w.offSize == 0 || w.offSize > 8 || w.refSize == 0 || w.refSize > 8 ||
		w.tableOff < headerSize || w.tableOff > end ||
		w.numObjects > (end-w.tableOff)/w.offSize || root >= w.numObjects {
		return 0, 0, errMalformed
	}
	// The decoder builds a table entry for every object, reachable or not, so
	// the object count is charged as nodes too.
	if l.MaxNodes < 0 || w.numObjects > uint64(l.MaxNodes) {
		return l.MaxNodes + 1, 0, fmt.Errorf("plist: more than %d nodes: %w", l.MaxNodes, ErrLimit)
	}
	err := w.visit(root, 0)
	return max(w.nodes, int(w.numObjects)), w.bytes, err //nolint:gosec // dismiss G115, numObjects <= MaxNodes
}

// visit walks the object at idx, where depth is the number of enclosing
// containers. Recursion is bounded by MaxDepth, which also ends reference
// cycles.
func (w *walker) visit(idx uint64, depth int) error {
	w.nodes++
	if w.nodes > w.l.MaxNodes {
		return fmt.Errorf("plist: more than %d nodes: %w", w.l.MaxNodes, ErrLimit)
	}
	if idx >= w.numObjects {
		return errMalformed
	}
	p := w.tableOff + idx*w.offSize
	off := readUint(w.data[p : p+w.offSize])
	if off < headerSize || off >= w.tableOff {
		return errMalformed
	}
	marker := w.data[off]
	pos := off + 1
	switch marker >> 4 {
	case 0x2: // real: the decoder accepts only 4 and 8 bytes, after allocating the declared size
		if marker != 0x22 && marker != 0x23 {
			return errMalformed
		}
	case 0x4, 0x5, 0x6: // data, ASCII string, UTF-16 string
		n, _, err := w.readCount(marker, pos)
		if err != nil {
			return err
		}
		if n > w.tableOff {
			return errMalformed
		}
		if marker>>4 == 0x6 {
			n *= 2
		}
		w.bytes += n
		if w.bytes > w.l.MaxBytes {
			return fmt.Errorf("plist: more than %d bytes of strings and data: %w", w.l.MaxBytes, ErrLimit)
		}
	case 0xa, 0xd: // array, dict (keys then values)
		if depth >= w.l.MaxDepth {
			return fmt.Errorf("plist: nesting deeper than %d: %w", w.l.MaxDepth, ErrLimit)
		}
		n, pos, err := w.readCount(marker, pos)
		if err != nil {
			return err
		}
		if n > w.tableOff {
			return errMalformed
		}
		if marker>>4 == 0xd {
			n *= 2
		}
		if n > (w.tableOff-pos)/w.refSize {
			return errMalformed
		}
		for range n {
			ref := readUint(w.data[pos : pos+w.refSize])
			pos += w.refSize
			if err := w.visit(ref, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

// readCount decodes the count in marker, or the integer object after it,
// returning the position after the count.
func (w *walker) readCount(marker byte, pos uint64) (uint64, uint64, error) {
	if marker&0xf != 0xf {
		return uint64(marker & 0xf), pos, nil
	}
	if pos >= w.tableOff {
		return 0, 0, errMalformed
	}
	n := uint64(1) << (w.data[pos] & 0xf)
	pos++
	if n > 8 || n > w.tableOff-pos {
		return 0, 0, errMalformed
	}
	return readUint(w.data[pos : pos+n]), pos + n, nil
}

func readUint(b []byte) uint64 {
	var n uint64
	for _, c := range b {
		n = n<<8 | uint64(c)
	}
	return n
}

// checkXML counts elements in one streaming pass, returning how many it
// counted. Syntax errors are left to the decoder, which rejects them at the
// same token; RawToken skips Token's namespace and tag-matching work.
func checkXML(data []byte, l Limits) (int, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	depth, nodes := 0, 0
	for {
		tok, err := d.RawToken()
		if err != nil {
			return nodes, nil
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "plist":
				continue
			case "array", "dict":
				depth++
				if depth > l.MaxDepth {
					return nodes, fmt.Errorf("plist: nesting deeper than %d: %w", l.MaxDepth, ErrLimit)
				}
			}
			nodes++
			if nodes > l.MaxNodes {
				return nodes, fmt.Errorf("plist: more than %d nodes: %w", l.MaxNodes, ErrLimit)
			}
		case xml.EndElement:
			if t.Name.Local == "array" || t.Name.Local == "dict" {
				depth--
			}
		}
	}
}
