package dataflattentable

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/orbit/pkg/dataflatten"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/tablehelpers"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

func TestOutputSizeMatchesToMap(t *testing.T) {
	t.Parallel()
	rows := []dataflatten.Row{
		{Path: nil, Value: "root"},
		{Path: []string{"a"}, Value: "1"},
		{Path: []string{"a", "bb"}, Value: ""},
		{Path: []string{"a", "bb", "ccc", ""}, Value: "xyz"},
	}
	rowData := map[string]string{"path": "/some/file", "extra": "e"}

	want := len(rows) * rowOverheadBytes
	for _, r := range ToMap(rows, "a/*", rowData) {
		for _, v := range r {
			want += len(v)
		}
	}
	require.Equal(t, want, outputSize(rows, "a/*", rowData))
}

func TestGenerateOutputLimit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, name := range []string{"1.json", "2.json", "3.json"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(`{"k":"v"}`), 0o600))
	}
	qc := tablehelpers.MockQueryContext(map[string][]string{"path": {filepath.Join(dir, "%.json")}})
	perFile := outputSize([]dataflatten.Row{{Path: []string{"k"}, Value: "v"}}, "*",
		map[string]string{"path": filepath.Join(dir, "1.json")})

	tbl := Table{logger: zerolog.Nop(), flattenFileFunc: dataflatten.JsonFile, maxOutputBytes: 2*perFile + 1}
	_, err := tbl.generate(t.Context(), qc)
	require.ErrorContains(t, err, "output exceeds maximum")

	tbl.maxOutputBytes = 3 * perFile
	rows, err := tbl.generate(t.Context(), qc)
	require.NoError(t, err)
	require.Len(t, rows, 3)

	// ~100 KB of input that flattens to ~200 MB of output.
	amplifying := `{"` + strings.Repeat("k", 100_000) + `":[` + strings.Repeat("1,", 999) + `1]}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "1.json"), []byte(amplifying), 0o600))
	tbl.maxOutputBytes = 0
	_, err = tbl.generate(t.Context(), qc)
	require.ErrorContains(t, err, "output exceeds maximum")
}
