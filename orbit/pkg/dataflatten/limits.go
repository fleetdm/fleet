package dataflatten

import (
	"fmt"
	"io"
	"os"

	"github.com/docker/go-units"
)

// MaxFileSize caps how much of a source file is read. Files are often
// writable by unprivileged users, and parsing happens in root orbit.
const MaxFileSize = 10 * units.MiB

// ReadFileLimited reads path, failing if it holds more than max bytes. The
// read itself is the check: a stat first would race with the file's writer.
func ReadFileLimited(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("file %s exceeds maximum size of %d bytes", path, max)
	}
	return data, nil
}
