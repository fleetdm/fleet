// based on github.com/kolide/launcher/pkg/osquery/tables
package dataflatten

import (
	"bytes"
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
	if err := checkJSON(rawdata); err != nil {
		return nil, err
	}

	var data interface{}

	if err := json.Unmarshal(rawdata, &data); err != nil {
		return nil, fmt.Errorf("unmarshalling json: %w", err)
	}

	return Flatten(data, opts...)
}

// checkJSON counts nodes (values, keys and containers) in a streaming pass, so
// an oversized document is rejected before it is decoded. It handles a stream
// of values, as JSONL is. Syntax errors are left to the decoder to report.
func checkJSON(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	nodes := 0
	for {
		tok, err := d.Token()
		if err != nil {
			return nil
		}
		if tok == json.Delim('}') || tok == json.Delim(']') {
			continue
		}
		if nodes++; nodes > MaxJSONNodes {
			return fmt.Errorf("json exceeds maximum of %d nodes", MaxJSONNodes)
		}
	}
}
