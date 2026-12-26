package apps

import (
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/fsutil"
	"os"
	"path/filepath"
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

func TestChatGPTProcessIdentity(t *testing.T) {
	k, ok := knownByName("chatgpt")
	if !ok {
		t.Fatal("missing ChatGPT entry")
	}
	const executable = "/Applications/ChatGPT.app/Contents/MacOS/ChatGPT"
	for _, tc := range []struct {
		name, exe string
		running   int
	}{
		{"ChatGPT", executable, 1},
		{"ChatGPT Dot", "/Applications/ChatGPT.app/Contents/Resources/Spot.app/Contents/MacOS/ChatGPT Dot", 0},
		{"ChatGPT", "/unrelated/ChatGPT", 0},
	} {
		a := App{Name: "chatgpt", execPath: executable}
		markRunning(&a, k, &proc.Snapshot{Procs: map[int]proc.Process{7: {Name: tc.name, Exe: tc.exe}}})
		if a.Running != tc.running || a.PID != 7*tc.running {
			t.Errorf("%s: got running=%d pid=%d", tc.name, a.Running, a.PID)
		}
	}
	// Platforms without a resolved bundle executable retain name matching.
	a := App{Name: "chatgpt"}
	markRunning(&a, k, &proc.Snapshot{Procs: map[int]proc.Process{7: {Name: "ChatGPT"}}})
	if a.Running != 1 || a.PID != 7 {
		t.Fatalf("name fallback changed: %+v", a)
	}
}

func TestSameExecutable(t *testing.T) {
	dir := t.TempDir()
	target, link := filepath.Join(dir, "ChatGPT"), filepath.Join(dir, "link")
	if err := os.WriteFile(target, []byte("binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if !sameExecutable(link, target) {
		t.Fatal("same executable through symlink rejected")
	}
	if sameExecutable("", "") || sameExecutable(target, filepath.Join(dir, "missing")) {
		t.Fatal("invalid executable accepted")
	}
}

func TestEnrichApps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "executable")
	if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantHash := fsutil.SHA256(path)
	if wantHash == "" {
		t.Fatal("fixture must be hashable")
	}
	rows := enrichApps([]App{
		{Name: "skydive", Running: 1, PID: 42, SHA256: "confined-hash", hashHandled: true, execPath: path},
		{Name: "ollama", execPath: path},
		{Name: "chatgpt", Path: path},
	}, &proc.Snapshot{Procs: map[int]proc.Process{7: {Name: "Ollama"}}})
	if rows[0].DisplayName != "skydive" || rows[0].SHA256 != "confined-hash" || rows[0].Running != 1 || rows[0].PID != 42 {
		t.Fatalf("platform state overwritten: %+v", rows[0])
	}
	if rows[1].ServesLocalAPI != 1 || rows[1].APIPort != 11434 || rows[1].Running != 1 || rows[1].PID != 7 || rows[1].SHA256 != wantHash {
		t.Fatalf("known app enrichment failed: %+v", rows[1])
	}
	if rows[2].SHA256 != wantHash || rows[2].Running != 0 || rows[2].PID != 0 {
		t.Fatalf("path hash fallback failed: %+v", rows[2])
	}
}
