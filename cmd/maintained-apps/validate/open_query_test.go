//go:build darwin || windows

package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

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

	// Stands in for osquery: a row when the stand-in table lacks the name the query looks for.
	original := runOsqueryi
	t.Cleanup(func() { runOsqueryi = original })
	runOsqueryi = func(_ context.Context, q string) ([]byte, error) {
		table, shipped, ok := strings.Cut(q, ") SELECT 1 WHERE")
		require.True(t, ok, q)
		name := strings.Split(shipped, "'")[1]
		if strings.Contains(strings.ToLower(table), "('"+name+"',") {
			return []byte("[]"), nil
		}
		return []byte(`[{"1":"1"}]`), nil
	}

	for _, tc := range []struct {
		name         string
		query        string
		added        []string
		existing     []string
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
		{name: "already installed", query: query("soffice.exe"), added: []string{helper}, existing: []string{soffice}, startMenu: []string{helper}, errIs: errOpenQueryNotChecked, errContains: "there before the install"},
		{name: "no query", added: []string{soffice}, errContains: "no open query"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			err := checkOpenQuery(t.Context(), slog.New(slog.NewTextHandler(&logs, nil)), tc.query, tc.added, tc.existing, tc.startMenu)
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
