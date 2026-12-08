package apps

import (
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/orbit/pkg/table/ai_tools/internal/proc"
)

func TestMatchKnown(t *testing.T) {
	cases := []struct {
		tokens  []string
		wantOK  bool
		want    string
		apiPort int
	}{
		{[]string{"Claude.app", "Claude", "com.anthropic.claude"}, true, "claude-desktop", 0},
		{[]string{"Ollama.app", "Ollama", "com.electron.ollama"}, true, "ollama", 11434},
		{[]string{"LM Studio.app", "LM Studio", "ai.lmstudio.app"}, true, "lm-studio", 1234},
		{[]string{"Slack.app", "Slack", "com.tinyspeck.slackmacgap"}, false, "", 0},
		{[]string{"Google Chrome.app", "Google Chrome"}, false, "", 0},
		{[]string{"Comet.app", "Comet", "ai.perplexity.comet"}, true, "comet", 0},
		{[]string{"Dia.app", "Dia", "company.thebrowser.dia"}, true, "dia", 0},
		{[]string{"Perplexity.app", "Perplexity", "ai.perplexity.macos"}, true, "perplexity", 0},

		// Windows uninstall entries and MSIX packages carry a bare display name
		// with no trailing delimiter; a genuine install must still match.
		{[]string{"Dia"}, true, "dia", 0},
		{[]string{"Jan"}, true, "jan", 1337},
		{[]string{"Comet"}, true, "comet", 0},
		{[]string{"Trae"}, true, "trae", 0},
		{[]string{"lms"}, true, "lm-studio-cli", 0},

		// A bounded occurrence after a mid-word one must still match: the
		// boundary scan may not stop at the first hit.
		{[]string{"NVIDIA Dia"}, true, "dia", 0},

		// Short tokens ("dia", "lms") must not match mid-word inside unrelated
		// software names.
		{[]string{"NVIDIA Control Panel"}, false, "", 0},
		{[]string{"NVIDIA Graphics Driver 591.86"}, false, "", 0},
		{[]string{"NVIDIA Install Application"}, false, "", 0},
		{[]string{"VLC media player"}, false, "", 0},
		{[]string{"Plex Media Server 1.43.1.10611 (x64)"}, false, "", 0},
		{[]string{"vs_minshellmsi"}, false, "", 0},
		{[]string{"vs_minshellmsires"}, false, "", 0},
		{[]string{"Windows Media Player.app"}, false, "", 0},

		// Granola and Grok Bot: macOS passes the bundle id, Windows the display name.
		{[]string{"Granola.app", "Granola", "com.granola.app"}, true, "granola", 0},
		{[]string{"Granola 7.722.1"}, true, "granola", 0},
		{[]string{"Grok Bot.app", "Grok Bot", "com.anysphere.sand"}, true, "grok-bot", 0},
		{[]string{"Grok Bot 0.78.3"}, true, "grok-bot", 0},
		{[]string{"Sand.app", "Sand", "com.anysphere.sand"}, true, "grok-bot", 0},
		{[]string{"GranolaBar"}, false, "", 0},
		{[]string{"grok"}, false, "", 0},
		{[]string{".grok"}, false, "", 0},
		{[]string{"grok.exe"}, false, "", 0},
	}
	for _, c := range cases {
		k, ok := matchKnown(c.tokens...)
		if ok != c.wantOK {
			t.Errorf("matchKnown(%v) ok=%v want %v", c.tokens, ok, c.wantOK)
			continue
		}
		if ok && (k.name != c.want || k.apiPort != c.apiPort) {
			t.Errorf("matchKnown(%v) = name=%q apiPort=%d want name=%q apiPort=%d",
				c.tokens, k.name, k.apiPort, c.want, c.apiPort)
		}
	}
}

func TestMarkRunningWordBoundary(t *testing.T) {
	dia := knownApp{name: "dia", processNames: []string{"dia"}}

	// A short token like "dia" must not match unrelated processes by substring
	// (e.g. macOS "mediaanalysisd" contains "dia").
	var falsePos App
	markRunning(&falsePos, dia, &proc.Snapshot{Procs: map[int]proc.Process{
		42: {PID: 42, Name: "mediaanalysisd"},
	}})
	if falsePos.Running != 0 {
		t.Errorf("dia falsely matched mediaanalysisd: Running=%d PID=%d", falsePos.Running, falsePos.PID)
	}

	// A genuine match (exact, case-insensitive) is still detected.
	var match App
	markRunning(&match, dia, &proc.Snapshot{Procs: map[int]proc.Process{
		7: {PID: 7, Name: "Dia"},
	}})
	if match.Running != 1 || match.PID != 7 {
		t.Errorf("dia should match process \"Dia\": Running=%d PID=%d", match.Running, match.PID)
	}
}

func TestMatchVendor(t *testing.T) {
	cases := []struct {
		tokens []string
		want   string // "" = not an AI app
	}{
		// The same app as each platform describes it.
		{[]string{"DeepSeek Harness.app", "DeepSeek Harness", "com.deepseek.harness"}, "deepseek-harness"},
		{[]string{"DeepSeek Harness 1.4.2 (x64)"}, "deepseek-harness"},
		{[]string{"deepseek-harness.desktop", "DeepSeek Harness", "/opt/DeepSeek Harness/deepseek-harness %U"}, "deepseek-harness"},
		{[]string{"DeepSeek.Harness", "DeepSeek Harness"}, "deepseek-harness"},

		// The vendor can sit in any identifying string, not only the name.
		{[]string{"Studio.app", "Studio", "ai.qwen.studio"}, "ai-qwen-studio"},
		{[]string{"Local LLM Runner"}, "local-llm-runner"},
		{[]string{"Microsoft.Copilot"}, "microsoft-copilot"},

		// A catalog app keeps its catalog name.
		{[]string{"ChatGPT.app", "ChatGPT", "com.openai.chat"}, "chatgpt"},

		// Whole words only, and no word that also names unrelated software.
		{[]string{"Gemini 2.app", "Gemini 2", "com.macpaw.site.Gemini2"}, ""},
		{[]string{"Copilot.app", "Copilot", "com.copilot.production"}, ""},
		{[]string{"Harness Delegate"}, ""},
		{[]string{"Datadog Agent"}, ""},
		{[]string{"MBR to GPT Converter"}, ""},
		{[]string{"Ollamaless"}, ""},
		{[]string{"Slack.app", "Slack", "com.tinyspeck.slackmacgap"}, ""},
	}
	for _, c := range cases {
		k, ok := matchKnown(c.tokens...)
		if ok != (c.want != "") || k.name != c.want {
			t.Errorf("matchKnown(%v) = %q, %v; want %q", c.tokens, k.name, ok, c.want)
		}
	}
}

// An app matched by vendor has no catalog entry, so its liveness comes from a
// process named after the app.
func TestScanMarksVendorAppRunning(t *testing.T) {
	a := App{Name: "deepseek-harness"}
	k, ok := knownByName(a.Name)
	if ok {
		t.Fatalf("unexpected catalog entry %+v", k)
	}
	for _, procName := range []string{"DeepSeek Harness", "DeepSeek Harness.exe", "deepseek-harness"} {
		got := App{Name: "deepseek-harness"}
		markRunning(&got, knownApp{processNames: []string{"deepseek-harness", "deepseek harness"}},
			&proc.Snapshot{Procs: map[int]proc.Process{9: {PID: 9, Name: procName}}})
		if got.Running != 1 || got.PID != 9 {
			t.Errorf("process %q not matched", procName)
		}
	}
}

// App names come from files any user can create, so vendor matches are
// bounded: a catalog app is never dropped, and the rest stop at the cap.
func TestCapVendorApps(t *testing.T) {
	apps := []App{{Name: "claude-desktop"}}
	for i := range maxVendorApps + 100 {
		apps = append(apps, App{Name: "deepseek-" + string(rune('a'+i%26)) + string(rune('a'+i/26))})
	}
	apps = append(apps, App{Name: "ollama"})

	got := capVendorApps(apps)
	if len(got) != maxVendorApps+2 {
		t.Fatalf("got %d apps, want %d", len(got), maxVendorApps+2)
	}
	if got[0].Name != "claude-desktop" || got[len(got)-1].Name != "ollama" {
		t.Errorf("catalog apps dropped: first=%q last=%q", got[0].Name, got[len(got)-1].Name)
	}
}

func TestAppSlugBounded(t *testing.T) {
	k, ok := matchKnown("DeepSeek " + strings.Repeat("x", 5000))
	if !ok || len(k.name) > 64 {
		t.Errorf("slug len=%d ok=%v, want <= 64", len(k.name), ok)
	}
}
