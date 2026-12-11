// based on github.com/kolide/launcher/pkg/osquery/tables
package dataflatten

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

func JsonlFile(file string, opts ...FlattenOpts) ([]Row, error) {
	rawdata, err := ReadFileLimited(file, MaxFileSize)
	if err != nil {
		return nil, err
	}
	if err := checkJSON(rawdata); err != nil {
		return nil, err
	}
	return Jsonl(bytes.NewReader(rawdata), opts...)
}

func Jsonl(r io.Reader, opts ...FlattenOpts) ([]Row, error) {
	decoder := json.NewDecoder(r)
	var objects []interface{}

	for {
		var object interface{}
		err := decoder.Decode(&object)

		switch {
		case err == nil:
			objects = append(objects, object)
		case err == io.EOF:
			return Flatten(objects, opts...)
		default:
			return nil, fmt.Errorf("unmarshalling jsonl: %w", err)
		}
	}
}
