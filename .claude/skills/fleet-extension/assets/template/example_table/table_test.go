package example_table

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/osquery/osquery-go/plugin/table"
	"github.com/stretchr/testify/require"
)

func TestParse(t *testing.T) {
	// Captured from a real host. Keep one fixture per tool version and platform you support.
	out, err := os.ReadFile("testdata/df-macos.txt")
	require.NoError(t, err)

	rows, err := parse(out)
	require.NoError(t, err)
	require.Equal(t, []map[string]string{
		{"filesystem": "/dev/disk3s1s1", "size_kb": "971350180", "available_kb": "312345678", "mounted_on": "/"},
		{"filesystem": "map auto_home", "size_kb": "0", "available_kb": "0", "mounted_on": "/System/Volumes/Data/home"},
		{"filesystem": "/dev/disk5s1", "size_kb": "1048576", "available_kb": "1024", "mounted_on": "/Volumes/My Disk"},
	}, rows)
}

// Every row key has to be a declared column: osquery drops the others silently.
func TestRowsMatchColumns(t *testing.T) {
	declared := map[string]bool{}
	for _, c := range Columns() {
		declared[c.Name] = true
	}
	rows, err := parse([]byte("Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/a 3 1 2 33% /\n"))
	require.NoError(t, err)
	require.Len(t, rows[0], len(declared))
	for k := range rows[0] {
		require.True(t, declared[k], "undeclared column %s", k)
	}
}

func TestParseKeepsNamesIntact(t *testing.T) {
	rows, err := parse([]byte("Filesystem\n//nas/a 1 2 3 4% 300 100 200 33% /mnt/x\n/dev/a 3 1 2 33% /Volumes/My  Disk\n"))
	require.NoError(t, err)
	require.Equal(t, "//nas/a 1 2 3 4%", rows[0]["filesystem"])
	require.Equal(t, "300", rows[0]["size_kb"])
	require.Equal(t, "/Volumes/My  Disk", rows[1]["mounted_on"])
}

func TestParseUnexpectedOutput(t *testing.T) {
	for _, out := range []string{
		"",
		"command changed its format\n",
		"Filesystem\n/dev/a 1 2\n",
		"Filesystem\n/dev/a 3 1 bad 33% /\n",
		"Filesystem\n/dev/a 3 1 2 33% /Volumes/x 9 9 9 9% /y\n", // two possible splits
	} {
		_, err := parse([]byte(out))
		require.Error(t, err, "%q must fail instead of returning no rows", out)
	}
}

func TestGenerate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses /bin/sh scripts")
	}

	t.Run("not installed returns no rows", func(t *testing.T) {
		useTool(t, filepath.Join(t.TempDir(), "missing"))
		rows, err := Generate(t.Context(), table.QueryContext{})
		require.NoError(t, err)
		require.Empty(t, rows)
	})

	t.Run("failure is an error, not zero rows", func(t *testing.T) {
		useTool(t, script(t, "echo denied >&2; exit 3"))
		_, err := Generate(t.Context(), table.QueryContext{})
		require.ErrorContains(t, err, "denied")
	})

	t.Run("a tool that can't start is an error, not zero rows", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "tool")
		require.NoError(t, os.WriteFile(path, []byte("#!/missing/interpreter\n"), 0o700))
		useTool(t, path)
		_, err := Generate(t.Context(), table.QueryContext{})
		require.Error(t, err)
	})

	t.Run("output is capped", func(t *testing.T) {
		useTool(t, script(t, "while :; do echo 0123456789012345678901234567890123456789; done"))
		_, err := Generate(t.Context(), table.QueryContext{})
		require.ErrorIs(t, err, errOutputTooBig)
	})

	t.Run("deadline stops the tool", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		useTool(t, script(t, "sleep 60"))
		_, err := Generate(ctx, table.QueryContext{})
		require.True(t, errors.Is(err, context.Canceled), "got %v", err)
	})
}

func useTool(t *testing.T, path string) {
	old := toolPaths
	toolPaths = []string{path}
	t.Cleanup(func() { toolPaths = old })
}

func script(t *testing.T, body string) string {
	path := filepath.Join(t.TempDir(), "tool")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+strings.TrimSpace(body)+"\n"), 0o700))
	return path
}
