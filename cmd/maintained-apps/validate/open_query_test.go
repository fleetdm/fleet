//go:build darwin || windows

package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"
)

// runQueriesInSQLite replaces osqueryi with SQLite, the engine that osquery runs queries in.
func runQueriesInSQLite(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	original := runOsqueryi
	t.Cleanup(func() {
		runOsqueryi = original
		require.NoError(t, db.Close())
	})
	runOsqueryi = func(ctx context.Context, query string) ([]byte, error) {
		rows, err := db.QueryContext(ctx, query)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		result := []struct{}{}
		for rows.Next() {
			result = append(result, struct{}{})
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return json.Marshal(result)
	}
}

func TestCheckOpenQuery(t *testing.T) {
	const (
		dir     = `C:\Program Files\LibreOffice\program\`
		soffice = dir + "soffice.exe"
		helper  = dir + "gengal.exe"
		unins   = dir + "unins000.exe"
	)
	query := func(name string) string {
		return fmt.Sprintf("SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE LOWER(name) = '%s');", name)
	}

	runQueriesInSQLite(t)

	for _, tc := range []struct {
		name         string
		query        string
		added        []string
		startMenu    []string
		errIs        error
		errContains  string
		logsContains string
	}{
		{name: "matches the Start menu program", query: query("soffice.exe"), added: []string{helper, soffice}, startMenu: []string{soffice}, logsContains: "Open query check passed"},
		{name: "matches a program with no Start menu entry", query: query("soffice.exe"), added: []string{helper, soffice}, logsContains: "Open query check passed"},
		{name: "uninstall shortcut is ignored", query: query("soffice.exe"), added: []string{soffice, unins}, startMenu: []string{unins}, logsContains: "Open query check passed"},
		{name: "wrong name", query: query("libreoffice.exe"), added: []string{helper, soffice}, startMenu: []string{soffice}, errIs: errOpenQueryNoMatch, errContains: "the Start menu opens " + soffice},
		{name: "no name matches and nothing to open", query: query("libreoffice.exe"), added: []string{helper, unins}, startMenu: []string{unins}, logsContains: "isn't in the Start menu"},
		{name: "matches only a helper", query: query("gengal.exe"), added: []string{helper, soffice}, startMenu: []string{soffice}, errIs: errOpenQueryNotOpened, errContains: "but not one the Start menu opens (" + soffice},
		{name: "nothing installed", query: query("soffice.exe"), errIs: errOpenQueryNotChecked, errContains: "didn't add any programs"},
		{name: "never returns a row", query: "SELECT 1 WHERE 0;", added: []string{soffice}, startMenu: []string{soffice}, errContains: "would never update it"},
		{name: "matches every program", query: "SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE LOWER(name) LIKE '%.exe');", added: []string{soffice}, startMenu: []string{soffice}, errContains: "would never update it"},
		{name: "never returns a row and nothing installed", query: "SELECT 1 WHERE 0;", errContains: "would never update it"},
		{name: "no query", added: []string{soffice}, errContains: "no open query"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			err := checkOpenQuery(t.Context(), slog.New(slog.NewTextHandler(&logs, nil)), tc.query, tc.added, tc.startMenu)
			if tc.errContains != "" {
				require.ErrorContains(t, err, tc.errContains)
				if tc.errIs != nil {
					require.ErrorIs(t, err, tc.errIs)
				}
			} else {
				require.NoError(t, err)
			}
			if tc.logsContains != "" {
				require.Contains(t, logs.String(), tc.logsContains)
			} else {
				require.Empty(t, logs.String())
			}
		})
	}
}

func TestIsOpenQueryException(t *testing.T) {
	noMatch := fmt.Errorf("%w: details", errOpenQueryNoMatch)
	notOpened := fmt.Errorf("%w: details", errOpenQueryNotOpened)

	require.True(t, isOpenQueryException("teamviewer-host/windows", noMatch))
	require.True(t, isOpenQueryException("blender/windows", notOpened))
	require.False(t, isOpenQueryException("blender/windows", noMatch), "only the expected error is excused")
	require.False(t, isOpenQueryException("libreoffice/windows", noMatch))

	for slug := range openQueryExceptions {
		require.FileExists(t, "../../../ee/maintained-apps/outputs/"+slug+".json")
	}
}

func TestOpenQueryMatches(t *testing.T) {
	runQueriesInSQLite(t)

	const byFolder = `SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE LOWER(name) IN ('launcher.exe','launcher_x64.exe') AND LOWER(path) LIKE '%\devolutions\launcher\%');`
	const byPrefix = `SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE LOWER(name) LIKE 'electrum%');`
	const byApostrophe = `SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE LOWER(name) = 'bob''s.exe');`

	manyPrograms := make([]string, 1000)
	for i := range manyPrograms {
		manyPrograms[i] = fmt.Sprintf(`C:\Program Files\Big Suite\bin\tool%04d.exe`, i)
	}

	for _, tc := range []struct {
		name        string
		query       string
		executables []string
		matches     bool
	}{
		{"folder", byFolder, []string{`C:\Program Files\Devolutions\Launcher\Launcher.exe`}, true},
		{"same name in another folder", byFolder, []string{`C:\Program Files\Rockstar Games\Launcher\Launcher.exe`}, false},
		{"another name in the folder", byFolder, []string{`C:\Program Files\Devolutions\Launcher\Updater.exe`}, false},
		{"prefix", byPrefix, []string{`C:\Program Files (x86)\Electrum\electrum-4.6.2.exe`}, true},
		{"prefix in the middle of the name", byPrefix, []string{`C:\Electrum\run-electrum.exe`}, false},
		{"apostrophe", byApostrophe, []string{`C:\Bob's Apps\Bob's.exe`}, true},
		{"apostrophe in another program", byFolder, []string{`C:\Bob's Apps\Bob's.exe`}, false},
		{"last of several tables", byPrefix, append(slices.Clone(manyPrograms), `C:\Electrum\electrum.exe`), true},
		{"none of several tables", byPrefix, manyPrograms, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			matches, err := openQueryMatches(t.Context(), tc.query, tc.executables)
			require.NoError(t, err)
			require.Equal(t, tc.matches, matches)
		})
	}
}

func TestReportOpenQuery(t *testing.T) {
	noMatch := fmt.Errorf("%w: details", errOpenQueryNoMatch)
	for _, tc := range []struct {
		name           string
		slug           string
		err            error
		failed, warned bool
		logsContain    []string
	}{
		{name: "passed", slug: "libreoffice/windows"},
		{name: "wrong name", slug: "libreoffice/windows", err: noMatch, failed: true, logsContain: []string{"level=ERROR", "Open query check failed", "Set open_process_names"}},
		{name: "query error", slug: "libreoffice/windows", err: errors.New("executing open query"), failed: true, logsContain: []string{"level=ERROR", "Open query check failed"}},
		{name: "not checked", slug: "libreoffice/windows", err: fmt.Errorf("%w, because", errOpenQueryNotChecked), warned: true, logsContain: []string{"level=WARN"}},
		{name: "exception", slug: "teamviewer-host/windows", err: noMatch, logsContain: []string{"level=INFO", "expected for this app"}},
		{name: "exception with another error", slug: "blender/windows", err: noMatch, failed: true, logsContain: []string{"level=ERROR"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			failed, warned := reportOpenQuery(t.Context(), slog.New(slog.NewTextHandler(&logs, nil)), tc.slug, tc.err)
			require.Equal(t, tc.failed, failed)
			require.Equal(t, tc.warned, warned)
			for _, want := range tc.logsContain {
				require.Contains(t, logs.String(), want)
			}
		})
	}
}

func TestStandInProcessTables(t *testing.T) {
	require.Empty(t, standInProcessTables(nil))
	require.Equal(t,
		[]string{`WITH processes(name, path, cmdline) AS (VALUES ('Bob''s.exe','C:\Bob''s.exe',''),('b.exe','C:\x\b.exe','')) `},
		standInProcessTables([]string{`C:\Bob's.exe`, `C:\x\b.exe`}))

	var executables []string
	for i := range 1000 {
		executables = append(executables, fmt.Sprintf(`C:\Program Files\Big Suite\bin\tool%04d.exe`, i))
	}
	tables := standInProcessTables(executables)
	require.Greater(t, len(tables), 1)
	all := strings.Join(tables, "")
	for _, exe := range executables {
		require.Equal(t, 1, strings.Count(all, exe))
	}
	for _, table := range tables {
		require.Less(t, len(table), 32_767/2)
	}
}
