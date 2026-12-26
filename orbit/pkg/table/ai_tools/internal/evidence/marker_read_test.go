package evidence

import (
	"github.com/stretchr/testify/require"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Only the first 64 KiB of a config decides whether it mentions MCP.
func TestFileMentionsMCPReadsHeadOnly(t *testing.T) {
	dir := t.TempDir()
	head := filepath.Join(dir, "head.json")
	write(t, head, `{"mcpServers":{}}`+strings.Repeat(" ", 1<<20))
	require.True(t, fileMentionsMCP(head))

	tail := filepath.Join(dir, "tail.json")
	write(t, tail, strings.Repeat(" ", 1<<20)+`{"mcpServers":{}}`)
	require.False(t, fileMentionsMCP(tail))

	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(head, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	require.False(t, fileMentionsMCP(link), "a link is never followed")
}
