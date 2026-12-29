// based on github.com/kolide/launcher/pkg/osquery/tables
package dataflatten

import (
	"fmt"

	"github.com/fleetdm/fleet/v4/pkg/plist"
)

func PlistFile(file string, opts ...FlattenOpts) ([]Row, error) {
	rawdata, err := ReadFileLimited(file, MaxFileSize)
	if err != nil {
		return nil, err
	}
	return Plist(rawdata, opts...)
}

func Plist(rawdata []byte, opts ...FlattenOpts) ([]Row, error) {
	var data interface{}

	if err := plist.Unmarshal(rawdata, &data, plist.DefaultLimits); err != nil {
		return nil, fmt.Errorf("unmarshalling plist: %w", err)
	}

	return Flatten(data, opts...)
}
