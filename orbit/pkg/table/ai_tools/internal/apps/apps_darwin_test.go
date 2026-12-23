//go:build darwin

package apps

import (
	"fmt"
	boundedplist "github.com/fleetdm/fleet/v4/pkg/plist"
	"os"
	"path/filepath"
	"testing"

	"github.com/fleetdm/fleet/v4/orbit/pkg/table/ai_tools/internal/proc"
	"howett.net/plist"

	"github.com/fleetdm/fleet/v4/orbit/pkg/table/internal/homes"
)

// TestScanAppsRejectsExecutableTraversal verifies that a CFBundleExecutable
// containing path traversal in a user-writable Info.plist does not yield an
// execPath escaping the bundle — Scan would otherwise hash that path as root.
func TestScanAppsRejectsExecutableTraversal(t *testing.T) {
	home := t.TempDir()
	contents := filepath.Join(home, "Applications", "Msty.app", "Contents")
	if err := os.MkdirAll(contents, 0o755); err != nil {
		t.Fatal(err)
	}
	// "msty" is a known AI app that is very unlikely to be installed in the
	// machine's real /Applications (which scanApps also walks), so the match
	// below refers to this fixture.
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleName</key><string>Msty</string>
<key>CFBundleIdentifier</key><string>com.msty.app</string>
<key>CFBundleExecutable</key><string>../../../../../../../../etc/passwd</string>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}

	var msty *App
	for _, a := range scanApps([]homes.Home{{Dir: home}}, nil) {
		if a.Name == "msty" {
			found := a
			msty = &found
		}
	}
	if msty == nil {
		t.Fatal("Msty.app fixture not detected")
	}
	if msty.execPath != "" {
		t.Errorf("execPath = %q, want empty (traversal CFBundleExecutable must be rejected)", msty.execPath)
	}
	if msty.DisplayName != "Msty" {
		t.Errorf("DisplayName = %q, want the bundle's real name \"Msty\"", msty.DisplayName)
	}
}

func TestScanSkydive(t *testing.T) {
	for _, active := range []string{"idle", "runtime", "bundled"} {
		t.Run(active, func(t *testing.T) {
			root := t.TempDir()
			home := filepath.Join(root, "home")
			apps := filepath.Join(root, "Applications")
			chatgpt := filepath.Join(apps, "ChatGPT.app")
			bundled := filepath.Join(chatgpt, "Contents", "Resources", "Skydive.app")
			runtime := filepath.Join(home, ".codex", "skydive", "Skydive.app")
			writeTestBundle(t, chatgpt, "ChatGPT", "com.openai.codex", "ChatGPT", "1")
			writeTestBundle(t, bundled, "Skydive", "com.openai.sky.dive", "Skydive", "2")
			writeTestBundle(t, runtime, "Skydive", "com.openai.sky.dive", "Skydive", "3")
			// Other OpenAI components retain their existing classification.
			writeTestBundle(t, filepath.Join(apps, "Codex.app"), "Codex", "com.openai.codex", "Codex", "1")
			snap := &proc.Snapshot{Procs: map[int]proc.Process{}}
			wantPath, wantVersion, wantRunning := runtime, "3", 0
			if active != "idle" {
				wantRunning = 1
				if active == "bundled" {
					wantPath, wantVersion = bundled, "2"
				}
				snap.Procs[42] = proc.Process{Name: "Skydive", Exe: filepath.Join(wantPath, "Contents", "MacOS", "Skydive")}
			}
			rows := scanAppDirs([]homes.Home{{Dir: home}}, snap, []string{apps})
			if len(rows) != 2 {
				t.Fatalf("want ChatGPT and one Skydive row, got %+v", rows)
			}
			if rows[0].Name != "chatgpt" {
				t.Fatalf("ChatGPT changed: %+v", rows[0])
			}
			a := rows[1]
			if a.Name != "skydive" || a.Path != wantPath || a.Version != wantVersion || a.Running != wantRunning || a.PID != 42*wantRunning {
				t.Fatalf("unexpected Skydive row: %+v", a)
			}
			// Runtime copy is optional; a bundled-only install is still detected.
			if err := os.RemoveAll(runtime); err != nil {
				t.Fatal(err)
			}
			rows = scanAppDirs([]homes.Home{{Dir: home}}, nil, []string{apps})
			if len(rows) != 2 || rows[1].Path != bundled || rows[1].Scope != "system" {
				t.Fatalf("bundled fallback: %+v", rows)
			}
		})
	}
}

func TestSkydiveIdentityAndProcessCollisions(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "Skydive.app")
	for _, tc := range []struct{ id, executable string }{
		{"com.example.skydive", "Skydive"},
		{"com.openai.sky.dive.agent", "SkydiveHelper"},
		{"com.openai.sky.dive", "../../outside"},
		{"com.openai.sky.dive", ""},
	} {
		writeTestBundle(t, path, "Skydive", tc.id, tc.executable, "1")
		if _, ok := readSkydive(path, "user", nil); ok {
			t.Fatalf("accepted %+v", tc)
		}
	}
	writeTestBundle(t, path, "Skydive", "com.openai.sky.dive", "Skydive", "1")
	for _, name := range []string{"Skydive", "SkydiveHelper", "Skydive Hub", "SkyComputerUseService", "ChatGPT", "codex"} {
		a, ok := readSkydive(path, "user", &proc.Snapshot{Procs: map[int]proc.Process{
			7: {Name: name, Exe: "/unrelated/Skydive"},
		}})
		if !ok || a.Running != 0 || a.PID != 0 {
			t.Fatalf("collision with %s: %+v", name, a)
		}
	}
	if _, ok := readSkydive(filepath.Join(root, "missing.app"), "user", nil); ok {
		t.Fatal("missing bundle detected")
	}
}

func TestSkydiveRuntimeOnly(t *testing.T) {
	home := t.TempDir()
	homesList := []homes.Home{{Dir: home}}
	if rows := scanAppDirs(homesList, nil, nil); len(rows) != 0 {
		t.Fatalf("empty home: %+v", rows)
	}
	path := filepath.Join(home, ".codex", "skydive", "Skydive.app")
	writeTestBundle(t, path, "Skydive", "com.openai.sky.dive", "Skydive", "1")
	rows := scanAppDirs(homesList, nil, nil)
	if len(rows) != 1 || rows[0].Path != path || rows[0].Scope != "user" {
		t.Fatalf("runtime-only: %+v", rows)
	}
}

func writeTestBundle(t *testing.T, path, name, id, executable, version string) {
	t.Helper()
	contents := filepath.Join(path, "Contents")
	if err := os.MkdirAll(filepath.Join(contents, "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contents, "MacOS", "Skydive"), []byte("fixture"), 0o700); err != nil { // #nosec G306 -- executable fixture in t.TempDir; never executed
		t.Fatal(err)
	}
	if err := os.MkdirAll(contents, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := plist.Marshal(infoPlist{BundleName: name, BundleID: id, Executable: executable, ShortVersion: version}, plist.XMLFormat)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSkydiveTopLevelBundleIdentity(t *testing.T) {
	apps := t.TempDir()
	// A renamed bundle containing "ChatGPT" must not be shadowed by ChatGPT.
	path := filepath.Join(apps, "ChatGPT Skydive.app")
	writeTestBundle(t, path, "ChatGPT Skydive", "com.openai.sky.dive", "Skydive", "1")
	rows := scanAppDirs(nil, nil, []string{apps})
	if len(rows) != 1 || rows[0].Name != "skydive" {
		t.Fatalf("top-level bundle: %+v", rows)
	}
}

func TestSkydiveRejectsIncompleteAndEscapingBundles(t *testing.T) {
	for _, component := range []string{"missing-executable", "Contents", "MacOS", "Info.plist"} {
		t.Run(component, func(t *testing.T) {
			root := t.TempDir()
			bundle := filepath.Join(root, "Skydive.app")
			writeTestBundle(t, bundle, "Skydive", "com.openai.sky.dive", "Skydive", "1")
			if component == "missing-executable" {
				if err := os.Remove(filepath.Join(bundle, "Contents", "MacOS", "Skydive")); err != nil {
					t.Fatal(err)
				}
			} else {
				path := filepath.Join(bundle, "Contents")
				if component != "Contents" {
					path = filepath.Join(path, component)
				}
				outside := filepath.Join(root, "outside")
				if err := os.Rename(path, outside); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, path); err != nil {
					t.Fatal(err)
				}
			}
			if _, ok := readSkydive(bundle, "user", nil); ok {
				t.Fatal("invalid bundle accepted")
			}
		})
	}
}

func TestSkydiveConfinedHash(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "Skydive.app")
	writeTestBundle(t, bundle, "Skydive", "com.openai.sky.dive", "Skydive", "1")
	a, ok := readSkydive(bundle, "user", nil)
	if !ok || !a.hashHandled || a.SHA256 == "" {
		t.Fatalf("missing confined hash: %+v", a)
	}
}

func TestBundlePlistDecoding(t *testing.T) {
	for _, format := range []int{plist.XMLFormat, plist.BinaryFormat} {
		t.Run(fmt.Sprint(format), func(t *testing.T) {
			bundle := filepath.Join(t.TempDir(), "Skydive.app")
			writeTestBundle(t, bundle, "Skydive", "com.openai.sky.dive", "Skydive", "1.2.3")
			want := infoPlist{BundleName: "Skydive", BundleID: "com.openai.sky.dive", Executable: "Skydive", ShortVersion: "1.2.3", BundleVersion: "456"}
			writePlist := func(value any) {
				t.Helper()
				data, err := plist.Marshal(value, format)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(bundle, "Contents", "Info.plist"), data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			writePlist(want)
			if got := readInfoPlist(bundle); got != want {
				t.Fatalf("CFBundle tags: got %+v want %+v", got, want)
			}
			app, ok := readSkydive(bundle, "user", nil)
			if !ok || app.DisplayName != want.BundleName || app.BundleID != want.BundleID || app.Version != want.ShortVersion {
				t.Fatalf("valid plist rejected: %+v", app)
			}
			want.ShortVersion = ""
			writePlist(want)
			if app, ok = readSkydive(bundle, "user", nil); !ok || app.Version != want.BundleVersion {
				t.Fatalf("version fallback changed: %+v", app)
			}
			var nested any = "leaf"
			for i := 0; i <= boundedplist.DefaultLimits.MaxDepth; i++ {
				nested = []any{nested}
			}
			writePlist(map[string]any{"CFBundleName": "Skydive", "CFBundleIdentifier": "com.openai.sky.dive", "CFBundleExecutable": "Skydive", "nested": nested})
			if got := readInfoPlist(bundle); got != (infoPlist{}) {
				t.Fatalf("over-depth plist accepted: %+v", got)
			}
			if _, ok := readSkydive(bundle, "user", nil); ok {
				t.Fatal("over-depth Skydive plist accepted")
			}
		})
	}
}
