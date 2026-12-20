package microsoft_mdm

import (
	"bytes"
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

// checkXMLDecodeCost scans data without keeping what it reads. It returns a bad request error when data nests too deep, or
// holds more elements that counted reports, or more attributes, than its size allows. Inside an element named
// rawContentElement, only the depth is checked. A syntax error is returned as is.
func checkXMLDecodeCost(data []byte, counted func(xml.Name) bool, rawContentElement string) error {
	maxCounted := max(minXMLLimit, len(data)/xmlBytesPerCountedElement)
	maxAttrs := max(minXMLLimit, len(data)/xmlBytesPerAttr)

	var depth, rawContentDepth, numCounted, numAttrs int
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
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
			numAttrs += len(t.Attr)
			if numAttrs > maxAttrs {
				return &fleet.BadRequestError{Message: fmt.Sprintf("XML has too many attributes for its size, the limit is %d", maxAttrs)}
			}
		case xml.EndElement:
			if depth == rawContentDepth {
				rawContentDepth = 0
			}
			depth--
		}
	}
}
