package apps

import (
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/ai_tools/internal/proc"
	"strings"
	"testing"
)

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
		{[]string{"DeepSeek Harness v1.4.2"}, "deepseek-harness"},
		{[]string{"DeepSeek Harness (1.4.2)"}, "deepseek-harness"},

		// A digit-leading word that is not a version belongs to the name.
		{[]string{"3D LLM Viewer"}, "3d-llm-viewer"},
		{[]string{"DeepSeek 3D Editor 2.0"}, "deepseek-3d-editor"},

		// The vendor can sit in any identifying string, not only the name.
		{[]string{"Studio.app", "Studio", "ai.qwen.studio"}, "ai-qwen-studio"},
		{[]string{"Local LLM Runner"}, "local-llm-runner"},
		{[]string{"Microsoft.Copilot"}, "microsoft-copilot"},

		// A catalog app keeps its catalog name.
		{[]string{"ChatGPT.app", "ChatGPT", "com.openai.chat"}, "chatgpt"},

		// Whole words only, and no word that also names unrelated software.
		{[]string{"Gemini 2.app", "Gemini 2", "com.macpaw.site.Gemini2"}, ""},
		{[]string{"Copilot.app", "Copilot", "com.copilot.production"}, ""},
		{[]string{"foo.desktop", "Foo", "/home/u/llm-tools/bin/foo %U"}, ""}, // vendor only in a path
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

// When the vendor is only in the bundle id, the process still carries the
// app's own name.
func TestScanVendorAppRunningByDisplayName(t *testing.T) {
	a := App{Name: "ai-qwen-studio", DisplayName: "Studio"}
	k := knownApp{processNames: []string{a.Name, "ai qwen studio", strings.ToLower(a.DisplayName)}}
	markRunning(&a, k, &proc.Snapshot{Procs: map[int]proc.Process{7: {PID: 7, Name: "Studio"}}})
	if a.Running != 1 || a.PID != 7 {
		t.Errorf("process not matched: %+v", a)
	}
}
