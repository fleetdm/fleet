// based on github.com/kolide/launcher/pkg/osquery/tables
package dataflatten

import (
	"fmt"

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
	mv, err := mxj.NewMapXml(rawdata)

	if err != nil {
		return nil, fmt.Errorf("mxj parse: %w", err)
	}

	return Flatten(mv.Old(), opts...)
}
