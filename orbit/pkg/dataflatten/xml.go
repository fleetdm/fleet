// based on github.com/kolide/launcher/pkg/osquery/tables
package dataflatten

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"

	"github.com/clbanning/mxj"
)

func XmlFile(file string, opts ...FlattenOpts) ([]Row, error) {
	rawdata, err := ReadFileLimited(file, MaxFileSize)
	if err != nil {
		return nil, err
	}

	return Xml(rawdata, opts...)
}

func Xml(rawdata []byte, opts ...FlattenOpts) ([]Row, error) {
	if err := checkXML(rawdata); err != nil {
		return nil, err
	}

	mv, err := mxj.NewMapXml(rawdata)

	if err != nil {
		return nil, fmt.Errorf("mxj parse: %w", err)
	}

	return Flatten(mv.Old(), opts...)
}

// checkXML bounds depth and element count before mxj parses data, because mxj
// recurses once per nesting level with no limit. It tokenizes the way mxj does
// (strict decoder, stop after the root element) so it rejects nothing extra.
func checkXML(data []byte) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	depth, nodes := 0, 0
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("checking xml: %w", err)
		}

		switch tok.(type) {
		case xml.StartElement:
			depth++
			nodes++
			if depth > MaxXMLDepth {
				return fmt.Errorf("xml nesting exceeds maximum depth of %d: %w", MaxXMLDepth, ErrLimit)
			}
			if nodes > MaxXMLNodes {
				return fmt.Errorf("xml exceeds maximum of %d elements: %w", MaxXMLNodes, ErrLimit)
			}
		case xml.EndElement:
			depth--
			if depth == 0 {
				return nil
			}
		}
	}
}
