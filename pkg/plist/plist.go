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
	var err error
	if bytes.HasPrefix(data, []byte("bplist0")) {
		err = checkBinary(data, l)
	} else {
		err = checkXML(data, l)
	}
	if err != nil {
		return err
	}
	return plist.Unmarshal(data, v)
}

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

func checkBinary(data []byte, l Limits) error {
	if len(data) < headerSize+trailerSize {
		return errMalformed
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
		return errMalformed
	}
	return w.visit(root, 0)
}

// visit walks the object at idx, where depth is the number of enclosing
// containers. Recursion is bounded by MaxDepth, which also ends reference
// cycles.
func (w *walker) visit(idx uint64, depth int) error {
	w.nodes++
	if w.nodes > w.l.MaxNodes {
		return fmt.Errorf("plist: more than %d nodes", w.l.MaxNodes)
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
			return fmt.Errorf("plist: more than %d bytes of strings and data", w.l.MaxBytes)
		}
	case 0xa, 0xd: // array, dict (keys then values)
		if depth >= w.l.MaxDepth {
			return fmt.Errorf("plist: nesting deeper than %d", w.l.MaxDepth)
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

// checkXML counts elements in one streaming pass. XML can't share objects, so
// bytes are bounded by the input. Syntax errors are left to the decoder,
// which rejects them at the same token; RawToken skips Token's namespace and
// tag-matching work.
func checkXML(data []byte, l Limits) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	depth, nodes := 0, 0
	for {
		tok, err := d.RawToken()
		if err != nil {
			return nil
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "plist":
				continue
			case "array", "dict":
				depth++
				if depth > l.MaxDepth {
					return fmt.Errorf("plist: nesting deeper than %d", l.MaxDepth)
				}
			}
			nodes++
			if nodes > l.MaxNodes {
				return fmt.Errorf("plist: more than %d nodes", l.MaxNodes)
			}
		case xml.EndElement:
			if t.Name.Local == "array" || t.Name.Local == "dict" {
				depth--
			}
		}
	}
}
