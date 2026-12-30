package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"

	"github.com/fleetdm/fleet/v4/pkg/mdm/profilevalidation"
)

// windowsLearnPath is the profile generator's scrape of Microsoft Learn, which documents nodes the
// DDF zip leaves out. Learn pages change in place, so the committed scrape is what gets pinned.
const windowsLearnPath = "pkg/profilegenerator/schema/windows-csp-nodes.json"

type learnNodeData struct {
	GeneratedAt string `json:"generatedAt"`
	Nodes       []struct {
		LocURI     string   `json:"locUri"`
		Scopes     []string `json:"scopes"`
		Format     string   `json:"format"`
		Deprecated bool     `json:"deprecated"`
	} `json:"nodes"`
}

// addWindowsLearnNodes adds the Learn nodes the DDF zip doesn't have to the schema as source learn,
// and returns the pin for the data file. It runs right after convertWindows and never changes a
// node that's already there.
func addWindowsLearnNodes(ctx context.Context, logger *slog.Logger, path string, schema *profilevalidation.ProfileValidationSchema) (profilevalidation.WindowsLearnVersion, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return profilevalidation.WindowsLearnVersion{}, fmt.Errorf("read Learn node data: %w", err)
	}
	var learn learnNodeData
	if err := json.Unmarshal(data, &learn); err != nil {
		return profilevalidation.WindowsLearnVersion{}, fmt.Errorf("decode %s: %w", path, err)
	}
	if len(learn.Nodes) == 0 {
		return profilevalidation.WindowsLearnVersion{}, fmt.Errorf("%s has no nodes", path)
	}

	known := make(map[string]struct{}, len(schema.Windows))
	for locURI := range schema.Windows {
		known[foldWindowsPath(locURI)] = struct{}{}
	}
	added := 0
	for _, n := range learn.Nodes {
		locURI := learnLocURI(n.LocURI)
		if !strings.HasPrefix(locURI, "./") || strings.ContainsAny(locURI, "{}") || n.Format == "" {
			return profilevalidation.WindowsLearnVersion{}, fmt.Errorf("%s: invalid node %q with format %q", path, n.LocURI, n.Format)
		}
		locURIs := []string{locURI}
		// A node in both scopes is listed once, under ./Device.
		if rest, ok := strings.CutPrefix(locURI, "./Device/"); ok && slices.Contains(n.Scopes, "User") {
			locURIs = append(locURIs, "./User/"+rest)
		}
		for _, u := range locURIs {
			key := foldWindowsPath(u)
			if _, ok := known[key]; ok {
				continue
			}
			known[key] = struct{}{}
			node := &profilevalidation.WindowsNode{
				Format: profilevalidation.WindowsFormats{profilevalidation.WindowsFormat(n.Format)},
				Scope:  profilevalidation.WindowsScopeDevice,
				Source: profilevalidation.WindowsSourceLearn,
			}
			if strings.HasPrefix(u, "./User/") {
				node.Scope = profilevalidation.WindowsScopeUser
			}
			if n.Deprecated {
				node.Deprecated = &profilevalidation.WindowsDeprecated{}
			}
			schema.Windows[u] = node
			added++
			logger.DebugContext(ctx, "added Learn node", "loc_uri", u)
		}
	}
	logger.InfoContext(ctx, "added Learn nodes missing from the DDF drop", "path", path, "nodes", len(learn.Nodes), "added", added, "generated_at", learn.GeneratedAt)
	return profilevalidation.WindowsLearnVersion{SHA256: sha256Hex(data), GeneratedAt: learn.GeneratedAt}, nil
}

// learnLocURI writes a scraped LocURI the way the schema does: a {Placeholder} segment becomes "*".
func learnLocURI(locURI string) string {
	segs := strings.Split(locURI, "/")
	for i, seg := range segs {
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			segs[i] = "*"
		}
	}
	return strings.Join(segs, "/")
}

// foldWindowsPath makes paths to the same node compare equal, as the validator treats them: case
// doesn't matter, and ./Vendor/MSFT/X is ./Device/Vendor/MSFT/X.
func foldWindowsPath(locURI string) string {
	p := strings.ToLower(locURI)
	if rest, ok := strings.CutPrefix(p, "./device/"); ok {
		return "./" + rest
	}
	return p
}
