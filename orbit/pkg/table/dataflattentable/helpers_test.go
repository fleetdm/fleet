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

func TestGenerateFailsOnlyOnLimits(t *testing.T) {
	t.Parallel()
	tbl := Table{logger: zerolog.Nop(), flattenFileFunc: dataflatten.JsonFile}
	deep := strings.Repeat("[", dataflatten.MaxFlattenDepth+1) + "1" + strings.Repeat("]", dataflatten.MaxFlattenDepth+1)
	for name, tc := range map[string]struct {
		add  func(dir string) error
		fail bool
	}{
		"malformed":  {func(dir string) error { return os.WriteFile(filepath.Join(dir, "b.json"), []byte(`{"k":`), 0o600) }, false},
		"directory":  {func(dir string) error { return os.Mkdir(filepath.Join(dir, "b.json"), 0o700) }, false},
		"over limit": {func(dir string) error { return os.WriteFile(filepath.Join(dir, "b.json"), []byte(deep), 0o600) }, true},
	} {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "a.json"), []byte(`{"k":"v"}`), 0o600))
		require.NoError(t, tc.add(dir), name)
		qc := tablehelpers.MockQueryContext(map[string][]string{"path": {filepath.Join(dir, "%.json")}})

		rows, err := tbl.generate(t.Context(), qc)
		if tc.fail {
			require.ErrorIs(t, err, dataflatten.ErrLimit, name)
			require.ErrorContains(t, err, filepath.Join(dir, "b.json"), name)
			continue
		}
		require.NoError(t, err, name)
		require.Len(t, rows, 1, name)
	}
}
