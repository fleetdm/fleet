// Package apps detects installed AI desktop applications (and AI IDEs as apps)
// and whether they are running. Discovery is per-OS: macOS .app bundles +
// Info.plist, Windows uninstall registry keys, Linux .desktop files. Liveness
// comes from the shared process snapshot.
package apps

import (
	"strings"

	"github.com/fleetdm/fleet/v4/orbit/pkg/table/ai_tools/internal/proc"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/fsutil"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/homes"
)

// App is a detected AI desktop application.
type App struct {
	Name           string
	DisplayName    string
	Vendor         string
	Path           string
	BundleID       string
	Version        string
	PlatformSource string // applications | registry | appx | desktop-file
	Scope          string // system | user
	ServesLocalAPI int
	APIPort        int
	Running        int
	PID            int
	SHA256         string // hash of the app's primary executable (best-effort, diffable identity)

	execPath string // resolved executable file, set per-platform; hashed in Scan
}

type knownApp struct {
	name         string
	match        []string // tokens matched against display name / bundle id (lowercased)
	processNames []string // tokens matched against running process names (lowercased)
	apiPort      int      // local inference API port, if any
}

func knownApps() []knownApp {
	return []knownApp{
		{"claude-desktop", []string{"claude"}, []string{"claude"}, 0},
		{"chatgpt", []string{"chatgpt"}, []string{"chatgpt"}, 0},
		{"ollama", []string{"ollama"}, []string{"ollama"}, 11434},
		{"lm-studio", []string{"lm studio", "lmstudio", "lm-studio"}, []string{"lm studio", "lm-studio", "lmstudio"}, 1234},
		{"jan", []string{"jan"}, []string{"jan"}, 1337},
		{"gpt4all", []string{"gpt4all"}, []string{"gpt4all"}, 0},
		{"msty", []string{"msty"}, []string{"msty"}, 0},
		{"anythingllm", []string{"anythingllm", "anything llm"}, []string{"anythingllm"}, 0},
		{"comet", []string{"comet"}, []string{"comet"}, 0}, // Perplexity Comet (AI browser)
		{"dia", []string{"dia"}, []string{"dia"}, 0},       // Browser Company Dia (AI browser)
		{"perplexity", []string{"perplexity"}, []string{"perplexity"}, 0},
		{"cursor", []string{"cursor"}, []string{"cursor"}, 0},
		{"windsurf", []string{"windsurf"}, []string{"windsurf"}, 0},
		{"antigravity", []string{"antigravity"}, []string{"antigravity"}, 0},
		{"trae", []string{"trae"}, []string{"trae"}, 0},
		{"lm-studio-cli", []string{"lms"}, []string{"lms"}, 0},
		{"granola", []string{"granola", "com.granola.app"}, []string{"granola"}, 0},
		{"grok-bot", []string{"grok bot", "com.anysphere.sand"}, []string{"grok bot"}, 0}, // desktop app, not the Grok CLI
	}
}

// Scan returns all detected AI apps with running state filled in.
func Scan(homesList []homes.Home, snap *proc.Snapshot) []App {
	out := capVendorApps(scanApps(homesList)) // platform-specific (build-tagged)
	for i := range out {
		// Some discoveries carry no display name (e.g. a bare service binary);
		// fall back to the known-app key rather than reporting a nameless row.
		if out[i].DisplayName == "" {
			out[i].DisplayName = out[i].Name
		}
		k, ok := knownByName(out[i].Name)
		if !ok {
			// An app matched by vendor has no catalog entry; its process is
			// named after the app itself. The display name is included because
			// the row name comes from the bundle id when the vendor is only there.
			k = knownApp{name: out[i].Name, processNames: []string{
				out[i].Name, strings.ReplaceAll(out[i].Name, "-", " "), strings.ToLower(out[i].DisplayName),
			}}
		}
		if k.apiPort > 0 {
			out[i].ServesLocalAPI = 1
			out[i].APIPort = k.apiPort
		}
		markRunning(&out[i], k, snap)
		// Hash the primary executable (best-effort): per-platform execPath first,
		// falling back to Path when it points directly at a file.
		if h := fsutil.SHA256(out[i].execPath); h != "" {
			out[i].SHA256 = h
		} else {
			out[i].SHA256 = fsutil.SHA256(out[i].Path)
		}
	}
	return out
}

// maxVendorApps bounds the apps reported by vendor name alone. The catalog is a
// fixed list, but a vendor match is one row, and one hash of up to
// fsutil's size limit, per app name, and a user can create any number of
// app bundles, .desktop files or uninstall keys named after a vendor.
const maxVendorApps = 16

func capVendorApps(apps []App) []App {
	out, vendor := apps[:0], 0
	for _, a := range apps {
		if _, known := knownByName(a.Name); !known {
			if vendor++; vendor > maxVendorApps {
				continue
			}
		}
		out = append(out, a)
	}
	return out
}

// containsWordBoundary reports whether want appears in pn delimited by
// non-alphanumeric characters (or the string edges). Several match and
// processNames tokens are short, common substrings (e.g. "dia", "jan", "lms");
// a plain strings.Contains would falsely match unrelated programs like "NVIDIA
// Control Panel" or processes like "mediaanalysisd", reporting an AI app that
// was never installed or marking one Running with an unrelated PID. It scans
// every occurrence so a bounded match later in the string is still found.
func containsWordBoundary(pn, want string) bool {
	if want == "" {
		return false
	}
	for from := 0; from <= len(pn)-len(want); {
		i := strings.Index(pn[from:], want)
		if i < 0 {
			return false
		}
		i += from
		before := i == 0 || !isAlnum(pn[i-1])
		after := i+len(want) == len(pn) || !isAlnum(pn[i+len(want)])
		if before && after {
			return true
		}
		from = i + 1
	}
	return false
}

func isAlnum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// matchKnown finds the AI app a set of identifying strings belongs to. Tokens
// are matched at word boundaries, never mid-word: the joining NUL and the
// non-alphanumeric characters of display names, bundle ids, and file names all
// delimit words.
func matchKnown(tokens ...string) (knownApp, bool) {
	hay := strings.ToLower(strings.Join(tokens, "\x00"))
	for _, k := range knownApps() {
		for _, m := range k.match {
			if containsWordBoundary(hay, m) {
				return k, true
			}
		}
	}
	return matchVendor(tokens)
}

// aiVendorTokens name AI vendors and model families rather than products, so
// an app the catalog doesn't list ("DeepSeek Harness", "Qwen Studio") is still
// reported. Each must be unambiguous as a whole word: "gemini", "gpt",
// "copilot", "harness" and "agent" also name unrelated software.
var aiVendorTokens = []string{
	"deepseek", "openai", "anthropic", "qwen", "doubao",
	"mistralai", "mistral ai", "huggingface", "hugging face", "openrouter",
	"llama", "llm",
	"microsoft copilot", "microsoft.copilot", "github copilot",
}

// matchVendor reports an app whose identifying strings carry an AI vendor
// token. It is named after the first such string, because the catalog has no
// name for it.
func matchVendor(tokens []string) (knownApp, bool) {
	for _, tok := range tokens {
		// A path or command line (a .desktop Exec= value) names directories,
		// not the app: "/home/u/llm-tools/bin/foo" is not an AI app.
		if strings.ContainsAny(tok, `/\`) {
			continue
		}
		low := strings.ToLower(tok)
		for _, v := range aiVendorTokens {
			if !containsWordBoundary(low, v) {
				continue
			}
			if name := appSlug(low); name != "" {
				return knownApp{name: name}, true
			}
		}
	}
	return knownApp{}, false
}

// appSlug turns an app's display or file name into a stable identifier:
// "DeepSeek Harness 1.4.2 (x64)" and "DeepSeek Harness.app" both give
// "deepseek-harness", so an upgrade doesn't change the row's identifier.
func appSlug(low string) string {
	for _, ext := range []string{".app", ".desktop", ".exe"} {
		low = strings.TrimSuffix(low, ext)
	}
	var b strings.Builder
	for word := range strings.FieldsSeq(low) {
		if isVersionWord(word) {
			break // version and everything after it
		}
		for i := 0; i < len(word); i++ {
			c := word[i]
			if !isAlnum(c) {
				c = '-'
			}
			if c == '-' && (b.Len() == 0 || strings.HasSuffix(b.String(), "-")) {
				continue
			}
			b.WriteByte(c)
		}
		b.WriteByte('-')
	}
	slug := strings.ReplaceAll(b.String(), "--", "-")
	// The name comes from a file the user controls; keep the identifier short.
	if len(slug) > 64 {
		slug = slug[:64]
	}
	return strings.Trim(slug, "-")
}

// isVersionWord reports whether a word of an app name is a version ("1.4.2",
// "v2", "(1.4.2)") and not part of the product name ("3d").
func isVersionWord(w string) bool {
	w = strings.TrimPrefix(strings.Trim(w, "()"), "v")
	return w != "" && strings.Trim(w, "0123456789.") == "" && w[0] != '.'
}

func knownByName(name string) (knownApp, bool) {
	for _, k := range knownApps() {
		if k.name == name {
			return k, true
		}
	}
	return knownApp{}, false
}

func markRunning(a *App, k knownApp, snap *proc.Snapshot) {
	if snap == nil {
		return
	}
	for pid, p := range snap.Procs {
		pn := strings.ToLower(p.Name)
		if pn == "" {
			continue
		}
		for _, want := range k.processNames {
			if pn == want || containsWordBoundary(pn, want) {
				a.Running, a.PID = 1, pid
				return
			}
		}
	}
}
