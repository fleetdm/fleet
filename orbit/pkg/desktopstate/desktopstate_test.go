package desktopstate

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPath(t *testing.T) {
	require.Equal(t, filepath.Join("opt", "orbit", FileName), Path(filepath.Join("opt", "orbit", "identifier")))
}

func TestWriterAndRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	w := NewWriter(path)
	w.now = func() time.Time { return now }

	// Nothing is written until the server enables desktop notifications.
	w.SetConnected(true)
	w.Nudge()
	require.NoFileExists(t, path)
	require.Nil(t, Read(path, now))

	w.SetPollInterval(600)
	s := Read(path, now)
	require.NotNil(t, s)
	require.Equal(t, Version, s.Version)
	require.True(t, s.Connected)
	require.Equal(t, 600, s.SummaryPollInterval)
	require.Equal(t, now, s.UpdatedAt)
	gen := s.Generation
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o644), info.Mode().Perm())
	}

	w.Nudge()
	s = Read(path, now)
	require.NotNil(t, s)
	require.NotEqual(t, gen, s.Generation)

	w.SetConnected(false)
	s = Read(path, now)
	require.NotNil(t, s)
	require.False(t, s.Connected)

	// Stale files, and clocks moved back, are ignored.
	require.NotNil(t, Read(path, now.Add(StaleAfter)))
	require.Nil(t, Read(path, now.Add(StaleAfter+time.Second)))
	require.Nil(t, Read(path, now.Add(-StaleAfter-time.Second)))

	// Turning desktop notifications off removes the file.
	w.SetPollInterval(0)
	require.NoFileExists(t, path)
	require.Nil(t, Read(path, now))
}

func TestReadInvalid(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	now := time.Now()

	require.Nil(t, Read(path, now))
	require.Nil(t, Read(filepath.Join(dir, "missing", FileName), now))

	for _, content := range []string{
		`not json`,
		`{"v":2,"connected":true,"generation":1,"summary_poll_interval":600,"updated_at":"` + now.UTC().Format(time.RFC3339Nano) + `"}`,
		`{"v":1,"connected":true,"generation":1,"summary_poll_interval":0,"updated_at":"` + now.UTC().Format(time.RFC3339Nano) + `"}`,
	} {
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		require.Nil(t, Read(path, now), content)
	}
}

func TestWriterGenerationSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	w1 := NewWriter(path)
	w1.SetPollInterval(600)
	s1 := Read(path, time.Now())
	require.NotNil(t, s1)

	// A restarted orbit must not repeat a generation Fleet Desktop has seen.
	time.Sleep(time.Millisecond)
	w2 := NewWriter(path)
	w2.SetPollInterval(600)
	s2 := Read(path, time.Now())
	require.NotNil(t, s2)
	require.NotEqual(t, s1.Generation, s2.Generation)
}

func TestWriterRunRemovesFileOnExit(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	w := NewWriter(path)
	w.SetPollInterval(600)
	require.FileExists(t, path)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		w.Run(ctx)
		close(done)
	}()
	cancel()
	<-done
	require.NoFileExists(t, path)

	// Late events from subsystems stopping alongside don't bring it back.
	w.Nudge()
	w.SetConnected(true)
	require.NoFileExists(t, path)
}

func TestRemoveCleansTempFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	require.NoError(t, os.WriteFile(path, []byte("{}"), 0o600))
	require.NoError(t, os.WriteFile(path+".123.tmp", []byte("{"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "identifier"), []byte("x"), 0o600))
	require.NoError(t, Remove(path))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, "identifier", entries[0].Name())
}
