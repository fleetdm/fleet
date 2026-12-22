package microsoft_mdm

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"

	"github.com/fleetdm/fleet/v4/server/fleet"
)

// encoding/xml allocates far more for an element that becomes a new slice entry, or for an attribute, than the bytes that
// encode it: an empty <Status/> is 9 bytes and takes about 1.4 KB to decode. So the number of each is capped in proportion
// to the size of the body, which keeps the memory used to decode any body in line with that of a device's message of the
// same size. A device spends well over these many bytes on each command, item or attribute it sends.
const (
	maxXMLDepth               = 64
	xmlBytesPerCountedElement = 48
	xmlBytesPerAttr           = 32
	minXMLLimit               = 1000
	// The decoder grows one slice for the attributes of a start tag, which allocates several times its final size.
	maxXMLAttrsPerTag = 1000
)

// syncMLListElements are the SyncML elements that each decode into a new slice entry of fleet.SyncML.
var syncMLListElements = map[string]struct{}{
	fleet.CmdAdd:     {},
	fleet.CmdAlert:   {},
	fleet.CmdAtomic:  {},
	fleet.CmdDelete:  {},
	fleet.CmdExec:    {},
	fleet.CmdGet:     {},
	fleet.CmdReplace: {},
	fleet.CmdResults: {},
	fleet.CmdStatus:  {},
	"Raw":            {},
	"Item":           {},
}

// UnmarshalSyncML unmarshals a SyncML message from a device into v, after checking that decoding it can't take far more
// memory than its size.
func UnmarshalSyncML(data []byte, v any) error {
	isListElement := func(name xml.Name) bool {
		_, ok := syncMLListElements[name.Local]
		return ok
	}
	// A device can send raw XML in Data, which is kept as a string, so what Data holds is never decoded into slices.
	if err := checkXMLDecodeCost(data, isListElement, "Data"); err != nil {
		return err
	}
	return xml.Unmarshal(data, v)
}

// UnmarshalSoapRequest unmarshals an MS-MDE2 SOAP request into v, after checking that decoding it can't take far more
// memory than its size. Every element counts, since a device's requests hold few.
func UnmarshalSoapRequest(data []byte, v any) error {
	if err := checkXMLDecodeCost(data, func(xml.Name) bool { return true }, ""); err != nil {
		return err
	}
	return xml.Unmarshal(data, v)
}

// checkXMLDecodeCost scans the root element of data, as xml.Unmarshal reads it, without keeping what it reads. It returns a
// bad request error when data nests too deep, or holds more elements that counted reports, or more attributes, than its
// size allows. What an element named rawContentElement holds is kept as a string, so its elements are not counted, and its
// attributes are capped only per start tag. A syntax error is returned as is.
func checkXMLDecodeCost(data []byte, counted func(xml.Name) bool, rawContentElement string) error {
	maxCounted := max(minXMLLimit, len(data)/xmlBytesPerCountedElement)
	attrs := &attrCountingReader{data: data, maxAttrs: max(minXMLLimit, len(data)/xmlBytesPerAttr)}

	var depth, rawContentDepth, numCounted int
	dec := xml.NewDecoder(attrs)
	for {
		attrs.startToken(int(dec.InputOffset()), rawContentDepth > 0)
		tok, err := dec.RawToken()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth > maxXMLDepth {
				return &fleet.BadRequestError{Message: fmt.Sprintf("XML nests deeper than %d elements", maxXMLDepth)}
			}
			if rawContentDepth > 0 {
				continue
			}
			if t.Name.Local == rawContentElement {
				rawContentDepth = depth
			}
			if counted(t.Name) {
				numCounted++
				if numCounted > maxCounted {
					return &fleet.BadRequestError{Message: fmt.Sprintf("XML has too many elements for its size, the limit is %d", maxCounted)}
				}
			}
		case xml.EndElement:
			if depth == rawContentDepth {
				rawContentDepth = 0
			}
			depth--
			if depth == 0 {
				return nil
			}
		}
	}
}

// attrCountingReader gives data to the decoder one byte at a time and counts the attributes of each start tag as the decoder
// reads them. The decoder builds every attribute of a start tag before it returns the token, so counting the token's
// attributes would let a single tag with a whole body of them through first.
type attrCountingReader struct {
	data         []byte
	pos          int
	inStartTag   bool
	inRawContent bool
	quote        byte
	numAttrs     int
	numTagAttrs  int
	maxAttrs     int
}

// startToken takes the decoder's offset before it reads a token. Telling a start tag apart there, from its first two bytes,
// keeps the count exact without following comments, CDATA sections and directives, which can hold any byte the count looks
// for. The attributes of a start tag in raw content count only toward the cap for one tag.
func (r *attrCountingReader) startToken(offset int, inRawContent bool) {
	r.inStartTag = false
	r.inRawContent = inRawContent
	r.quote = 0
	r.numTagAttrs = 0
	if offset+1 < len(r.data) && r.data[offset] == '<' {
		switch r.data[offset+1] {
		case '/', '?', '!':
		default:
			r.inStartTag = true
		}
	}
}

func (r *attrCountingReader) ReadByte() (byte, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	b := r.data[r.pos]
	r.pos++
	if r.inStartTag {
		switch {
		case r.quote != 0:
			if b == r.quote {
				r.quote = 0
			}
		case b == '"' || b == '\'':
			r.quote = b
		case b == '>':
			r.inStartTag = false
		case b == '=':
			// The decoder, which is strict, takes every attribute with an = and allows no other = outside its value.
			if !r.inRawContent {
				r.numAttrs++
				if r.numAttrs > r.maxAttrs {
					return 0, &fleet.BadRequestError{Message: fmt.Sprintf("XML has too many attributes for its size, the limit is %d", r.maxAttrs)}
				}
			}
			r.numTagAttrs++
			if r.numTagAttrs > maxXMLAttrsPerTag {
				return 0, &fleet.BadRequestError{Message: fmt.Sprintf("XML has a start tag with more than %d attributes", maxXMLAttrsPerTag)}
			}
		}
	}
	return b, nil
}

// Read makes attrCountingReader an io.Reader. The decoder only calls ReadByte.
func (r *attrCountingReader) Read(p []byte) (int, error) {
	for i := range p {
		b, err := r.ReadByte()
		if err != nil {
			return i, err
		}
		p[i] = b
	}
	return len(p), nil
}
