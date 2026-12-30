// Package example_table implements the example_table table, which reports the
// size of each mounted file system according to df.
package example_table

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/osquery/osquery-go/plugin/table"
)

// TableName is the name used in queries.
const TableName = "example_table"

const (
	execTimeout    = 10 * time.Second
	maxOutputBytes = 1 << 20
	maxStderrBytes = 4 << 10
)

var (
	errNotInstalled = errors.New("not installed")
	errOutputTooBig = errors.New("output too large")

	// Absolute paths, because this runs as root. Swapped out in tests.
	toolPaths = []string{"/bin/df", "/usr/bin/df"}
)

// Columns returns the table's columns.
func Columns() []table.ColumnDefinition {
	return []table.ColumnDefinition{
		table.TextColumn("filesystem"),
		table.BigIntColumn("size_kb"),
		table.BigIntColumn("available_kb"),
		table.TextColumn("mounted_on"),
	}
}

// Generate returns one row per file system. It returns no rows if the tool
// isn't installed, and an error if the tool is there but can't be read, so
// that a policy never mistakes a failure for a clean host.
func Generate(ctx context.Context, _ table.QueryContext) ([]map[string]string, error) {
	out, err := runTool(ctx, toolPaths, "-kP")
	if errors.Is(err, errNotInstalled) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", TableName, err)
	}
	return parse(out)
}

func parse(out []byte) ([]map[string]string, error) {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if !strings.HasPrefix(lines[0], "Filesystem") {
		return nil, fmt.Errorf("%s: unexpected output format", TableName)
	}

	var rows []map[string]string
	for _, line := range lines[1:] {
		// A device name can contain spaces, so find the four numeric columns
		// (blocks, used, available, capacity%) instead of counting from the left.
		f := strings.Fields(line)
		i := 1
		for i+4 < len(f) && !(isNumber(f[i]) && isNumber(f[i+1]) && strings.HasSuffix(f[i+3], "%")) {
			i++
		}
		if i+4 >= len(f) {
			return nil, fmt.Errorf("%s: unexpected line format", TableName)
		}
		rows = append(rows, map[string]string{
			"filesystem":   strings.Join(f[:i], " "),
			"size_kb":      f[i],
			"available_kb": f[i+2],
			"mounted_on":   strings.Join(f[i+4:], " "),
		})
	}
	return rows, nil
}

func isNumber(s string) bool {
	_, err := strconv.ParseInt(s, 10, 64)
	return err == nil
}

// runTool runs the first of paths that exists, with a deadline, capped output,
// and a fixed environment.
func runTool(ctx context.Context, paths []string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()

	for _, path := range paths {
		stdout := &cappedBuffer{max: maxOutputBytes}
		stderr := &cappedBuffer{max: maxStderrBytes, truncate: true}
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Stdout, cmd.Stderr = stdout, stderr
		cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
		// Without WaitDelay, a grandchild holding the pipes open blocks Run past the deadline.
		cmd.WaitDelay = 2 * time.Second

		err := cmd.Run()
		switch {
		case stdout.overflowed:
			return nil, fmt.Errorf("running %s: %w", path, errOutputTooBig)
		case err == nil:
			return stdout.buf.Bytes(), nil
		case errors.Is(err, fs.ErrNotExist):
			continue
		case ctx.Err() != nil:
			return nil, fmt.Errorf("running %s: %w", path, ctx.Err())
		default:
			return nil, fmt.Errorf("running %s: %w: %s", path, err, strings.ToValidUTF8(strings.TrimSpace(stderr.buf.String()), "?"))
		}
	}
	return nil, errNotInstalled
}

// cappedBuffer holds up to max bytes. Past that it drops the rest if truncate
// is set, and otherwise fails the write, which stops the command.
type cappedBuffer struct {
	buf        bytes.Buffer
	max        int
	truncate   bool
	overflowed bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	room := b.max - b.buf.Len()
	if len(p) <= room {
		return b.buf.Write(p)
	}
	if !b.truncate {
		b.overflowed = true
		return 0, errOutputTooBig
	}
	b.buf.Write(p[:room])
	return len(p), nil
}
