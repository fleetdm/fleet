//go:build darwin || windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCloseAndReopenPaths(t *testing.T) {
	for _, tc := range []struct {
		name      string
		open      []string
		startMenu []string
		paths     []string
		notes     []string
	}{
		{
			name:      "shared folders",
			open:      []string{`C:\Program Files\A\a.exe`, `C:\program files (x86)\B\b.exe`, `C:\ProgramData\C\c.exe`, `C:\Tools\d.exe`},
			startMenu: []string{`C:\Program Files\A\A.exe`, `C:\program files (x86)\B\b.exe`, `C:\ProgramData\C\c.exe`, `C:\Tools\d.exe`},
			paths:     []string{`%ProgramFiles%\A\a.exe`, `%ProgramFiles(x86)%\B\b.exe`, `%ProgramData%\C\c.exe`, `C:\Tools\d.exe`},
		},
		{
			name:      "prefers what the Start menu opens",
			open:      []string{`C:\Program Files\Webex\x86\host.exe`, `C:\Program Files\Webex\host.exe`},
			startMenu: []string{`C:\Program Files\Webex\host.exe`, `C:\Program Files\Webex\uninstall.exe`},
			paths:     []string{`%ProgramFiles%\Webex\host.exe`},
		},
		{
			name:  "not in the Start menu",
			open:  []string{`C:\Program Files\Tool\tool.exe`},
			paths: []string{`%ProgramFiles%\Tool\tool.exe`},
			notes: []string{"not in the Start menu"},
		},
		{
			name:      "MSIX",
			open:      []string{`C:\Program Files\WindowsApps\Canva.Affinity_3.3.4.5118_arm64__8a0j1tnjnt4a4\App\Affinity.exe`},
			startMenu: []string{`C:\Program Files\WindowsApps\Canva.Affinity_3.3.4.5118_arm64__8a0j1tnjnt4a4\App\Affinity.exe`},
			paths:     []string{`%ProgramFiles%\WindowsApps\Canva.Affinity_*\App\Affinity.exe`},
		},
		{
			name:      "versions",
			open:      []string{`C:\Program Files\KiCad\9.0\bin\kicad.exe`, `C:\Program Files\Gantt\Gantt-3.4.exe`},
			startMenu: []string{`C:\Program Files\KiCad\9.0\bin\kicad.exe`, `C:\Program Files\Gantt\Gantt-3.4.exe`},
			paths:     []string{`%ProgramFiles%\KiCad\*\bin\kicad.exe`},
			notes:     []string{"version number in a folder name", "version number in the filename"},
		},
		{
			name:      "user's folder",
			open:      []string{`C:\Users\runneradmin\AppData\Local\App\app.exe`},
			startMenu: []string{`C:\Users\runneradmin\AppData\Local\App\app.exe`},
			notes:     []string{"installed in the user's folder"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			paths, notes := closeAndReopenPaths(tc.open, tc.startMenu)
			require.Equal(t, tc.paths, paths)
			require.Equal(t, tc.notes, notes)
			for _, path := range paths {
				require.False(t, matchesAppPath(path, `C:\Other\app.exe`))
			}
			// Each path matches a program it came from.
			for _, path := range paths {
				require.True(t, slices.ContainsFunc(tc.open, func(program string) bool { return matchesAppPath(path, program) }), path)
			}
		})
	}
}

func TestCheckCloseAndReopenPaths(t *testing.T) {
	const (
		firefox = `C:\Program Files\Mozilla Firefox\firefox.exe`
		updater = `C:\Program Files\Mozilla Firefox\updater.exe`
		query   = "SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE LOWER(name) = 'firefox.exe');"
	)
	original := runOsqueryi
	t.Cleanup(func() { runOsqueryi = original })
	runOsqueryi = func(_ context.Context, q string) ([]byte, error) {
		require.True(t, strings.HasSuffix(q, ") SELECT path FROM processes WHERE LOWER(name) = 'firefox.exe';"), q)
		rows := []map[string]string{}
		if strings.Contains(q, "('firefox.exe',") {
			rows = append(rows, map[string]string{"path": firefox}, map[string]string{"path": `C:\Users\a\AppData\Local\Microsoft\WindowsApps\firefox.exe`})
		}
		return json.Marshal(rows)
	}
	script := func(paths string) string {
		return "# comment\n$appPaths = @(" + paths + ") | ForEach-Object { [Environment]::ExpandEnvironmentVariables($_) }\nExit 0"
	}

	for _, tc := range []struct {
		name        string
		query       string
		script      string
		added       []string
		errContains string
		wantLog     bool
	}{
		{name: "no paths set", query: query, script: "Exit 0", added: []string{firefox, updater}, wantLog: true},
		{name: "one path matches", query: query, script: script(`'%programfiles(x86)%\Mozilla Firefox\firefox.exe', '%ProgramFiles%\Mozilla*\Firefox.exe'`), added: []string{firefox, updater}, wantLog: true},
		{name: "no path matches", query: query, script: script(`'%ProgramFiles%\Bob''s Firefox\firefox.exe'`), added: []string{firefox, updater}, errContains: `(%ProgramFiles%\Bob's Firefox\firefox.exe) match none`, wantLog: true},
		{name: "path of another program", query: query, script: script(`'%ProgramFiles%\Mozilla Firefox\updater.exe'`), added: []string{firefox, updater}, errContains: "match none", wantLog: true},
		// checkOpenQuery reports these.
		{name: "query matches nothing", query: query, script: script(`'%ProgramFiles%\Mozilla Firefox\updater.exe'`), added: []string{updater}},
		{name: "nothing added", query: query},
		{name: "other query", query: "SELECT 1;", added: []string{firefox}, errContains: "can't tell which programs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			err := checkCloseAndReopenPaths(t.Context(), slog.New(slog.NewTextHandler(&logs, nil)), tc.query, tc.script, tc.added, []string{firefox})
			if tc.errContains != "" {
				require.ErrorContains(t, err, tc.errContains)
			} else {
				require.NoError(t, err)
			}
			if tc.wantLog {
				require.Contains(t, logs.String(), `paths="[%ProgramFiles%\\Mozilla Firefox\\firefox.exe]"`)
			} else {
				require.Empty(t, logs.String())
			}
		})
	}
}
