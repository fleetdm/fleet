package evidence

import (
	"path/filepath"
	"strings"

	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/fsutil"
)

// markerMentionsMCP reports whether the marker file rel in d mentions MCP. The
// read stays inside the user's home: a directory on the way
// (~/project/.claude) can be a link, and the scan runs as root. A directory
// listed with no home recorded is read as fileMentionsMCP reads it.
func markerMentionsMCP(d fsutil.WalkedDir, rel string) bool {
	path := filepath.Join(d.Path, rel)
	if d.Home == "" {
		return fileMentionsMCP(path)
	}
	b, err := fsutil.ReadFileWithin(d.Home, path, 64<<10)
	if err != nil {
		return false
	}
	// The same test as fileMentionsMCP.
	s := string(b)
	return strings.Contains(s, "mcpServers") || strings.Contains(s, `"servers"`) ||
		strings.Contains(s, "mcp") || strings.Contains(s, "MCP")
}
