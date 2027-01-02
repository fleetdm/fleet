package packaging

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWindowsZeroTouchPaths(t *testing.T) {
	t.Chdir(t.TempDir())
	workstations := Options{Architecture: ArchArm64, FleetName: "Workstations"}
	for _, tc := range []struct {
		name      string
		writesMSI bool
		opt       Options
		folder    string
		msiPath   string
	}{
		{"named like the msi", false, workstations, "fleet-windows-arm64-workstations", ""},
		{"named by --outfile", false, Options{CustomOutfile: "out/kit/"}, "out/kit", ""},
		{"native tooling builds under build", false, Options{NativeTooling: true}, "build/fleet-windows-amd64", ""},
		{"keeps the msi", true, workstations, "fleet-windows-arm64-workstations", "fleet-windows-arm64-workstations.msi"},
		{"keeps the msi named by --outfile", true, Options{CustomOutfile: "out/kit.msi"}, "out/kit", "out/kit.msi"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writesMSI := WindowsZeroTouchWritesMSI
			WindowsZeroTouchWritesMSI = tc.writesMSI
			t.Cleanup(func() { WindowsZeroTouchWritesMSI = writesMSI })
			folder, msiPath, err := windowsZeroTouchPaths(tc.opt)
			require.NoError(t, err)
			assert.Equal(t, filepath.FromSlash(tc.folder), folder)
			assert.Equal(t, filepath.FromSlash(tc.msiPath), msiPath)
		})
	}

	require.NoError(t, os.WriteFile("kit", nil, 0o600))
	_, _, err := windowsZeroTouchPaths(Options{CustomOutfile: "kit"})
	require.ErrorContains(t, err, "kit already exists and isn't a folder")
}

func TestWriteWindowsZeroTouchFolder(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "kit")
	msi := []byte("not a real msi")
	require.NoError(t, writeWindowsZeroTouchFolder(folder, msi, ArchArm64))
	ppkg, err := os.ReadFile(filepath.Join(folder, windowsZeroTouchPackageFile))
	require.NoError(t, err)
	assert.Equal(t, "MSWIM\x00\x00\x00", string(ppkg[:8]))
	assert.Contains(t, string(ppkg), string(msi))
	first, err := os.ReadFile(filepath.Join(folder, windowsZeroTouchAnswerFile))
	require.NoError(t, err)
	assert.Contains(t, string(first), `processorArchitecture="arm64"`)
	assert.Contains(t, string(first), "<Group>Administrators</Group>")

	// Writing again replaces both files and leaves IT's own alone.
	require.NoError(t, os.WriteFile(filepath.Join(folder, "notes.txt"), []byte("mine"), 0o600))
	require.NoError(t, writeWindowsZeroTouchFolder(folder, msi, ArchAmd64))
	second, err := os.ReadFile(filepath.Join(folder, windowsZeroTouchAnswerFile))
	require.NoError(t, err)
	assert.Contains(t, string(second), `processorArchitecture="amd64"`)
	password := regexp.MustCompile(`<Value>[^<]+</Value>`)
	require.Regexp(t, password, string(first))
	assert.NotEqual(t, password.FindString(string(first)), password.FindString(string(second)),
		"each folder gets its own setup account password")
	notes, err := os.ReadFile(filepath.Join(folder, "notes.txt"))
	require.NoError(t, err)
	assert.Equal(t, "mine", string(notes))
	entries, err := os.ReadDir(folder)
	require.NoError(t, err)
	assert.Len(t, entries, 3)
}
