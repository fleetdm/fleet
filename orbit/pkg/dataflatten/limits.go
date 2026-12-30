package dataflatten

import (
	"fmt"
	"io"
	"os"
	"syscall"

	"github.com/docker/go-units"
	"github.com/fleetdm/fleet/v4/pkg/plist"
)

// ErrLimit is wrapped by every error for input over one of the limits below,
// including the plist decode limits.
var ErrLimit = plist.ErrLimit

// MaxFileSize caps how much of a source file is read.
const MaxFileSize = 10 * units.MiB

// ReadFileLimited reads path, failing if it isn't a regular file or holds more
// than max bytes. Both checks use the opened file, so the file checked is the
// file read. O_NONBLOCK keeps a FIFO from blocking the open until a writer
// appears.
func ReadFileLimited(path string, maxSize int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("file %s is not a regular file (%s)", path, info.Mode().Type())
	}

	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxSize {
		return nil, fmt.Errorf("file %s exceeds maximum size of %d bytes: %w", path, maxSize, ErrLimit)
	}
	return data, nil
}

// MaxFlattenDepth caps Flattener recursion, counting each nested plist as a
// level so a chain of plists embedded in plists is bounded too.
const MaxFlattenDepth = 128

// MaxNestedPlists caps how many plists embedded in values are expanded along
// one path. Each layer keeps a copy of the layers inside it, so memory grows
// quadratically with the chain length.
const MaxNestedPlists = 4

// MaxFlattenRows caps the rows one Flatten call produces.
const MaxFlattenRows = 1_000_000

// MaxJSONNodes and MaxINILines bound what a decoder builds in memory before
// flattening: 10 MiB of tiny elements would otherwise decode to millions of
// values (~1.2 GiB peak). INI is lower because go-ini sections are heavy.
const (
	MaxJSONNodes = 1_000_000
	MaxINILines  = 125_000
)

// Limits checked before parse_xml input reaches mxj.
const (
	MaxXMLDepth = 64
	MaxXMLNodes = 100_000
)
