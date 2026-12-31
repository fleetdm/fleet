//go:build linux || windows

package ppkg

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"
	"time"

	"github.com/Microsoft/go-winio/wim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestWIMReadsBack reads a package with go-winio's WIM reader, an implementation independent of this one.
func TestWIMReadsBack(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	var buf bytes.Buffer
	require.NoError(t, write(&buf, testMSI(), testPackageID, now, [16]byte{}))
	b := buf.Bytes()
	// go-winio accepts only a 32 KiB chunk size, which means nothing without compression; Windows accepts 0.
	binary.LittleEndian.PutUint32(b[20:], 0x8000)

	r, err := wim.NewReader(bytes.NewReader(b))
	require.NoError(t, err)
	require.Len(t, r.Image, 1)
	img := r.Image[0]
	assert.Equal(t, packageName, img.Name)
	assert.True(t, img.CreationTime.Time().Equal(now))

	// Breadth first, the order directories are stored in: go-winio's reader loses its place when it skips ahead.
	root, err := img.Open()
	require.NoError(t, err)
	type dir struct {
		f      *wim.File
		prefix string
	}
	got := map[string][]byte{}
	for queue := []dir{{root, ""}}; len(queue) > 0; queue = queue[1:] {
		children, err := queue[0].f.Readdir()
		require.NoError(t, err)
		for _, c := range children {
			path := queue[0].prefix + c.Name
			if c.IsDir() {
				queue = append(queue, dir{c, path + "/"})
				continue
			}
			assert.True(t, c.LastWriteTime.Time().Equal(now), path)
			rc, err := c.Open()
			require.NoError(t, err)
			data, err := io.ReadAll(rc)
			require.NoError(t, err)
			require.NoError(t, rc.Close())
			got[path] = data
		}
	}

	want := map[string][]byte{}
	for _, f := range msiTree(testMSI(), testPackageID) {
		want[f.path] = f.data
	}
	assert.Equal(t, want, got)
}
