// based on github.com/kolide/launcher/pkg/osquery/tables
package dataflatten

import (
	"encoding/json"
	"fmt"
)

func JsonFile(file string, opts ...FlattenOpts) ([]Row, error) {
	rawdata, err := ReadFileLimited(file, MaxFileSize)
	if err != nil {
		return nil, err
	}
	return Json(rawdata, opts...)
}

func Json(rawdata []byte, opts ...FlattenOpts) ([]Row, error) {
	var data interface{}

	if err := json.Unmarshal(rawdata, &data); err != nil {
		return nil, fmt.Errorf("unmarshalling json: %w", err)
	}

	return Flatten(data, opts...)
}
