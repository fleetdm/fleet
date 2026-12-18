package update

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	"github.com/fleetdm/fleet/v4/orbit/pkg/update/filestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/theupdateframework/go-tuf"
)

func TestInitializeDirectories(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	require.NoError(t, os.Chmod(tmpDir, constant.DefaultDirMode))

	opt := DefaultOptions
	opt.RootDirectory = tmpDir
	updater := Updater{opt: opt}
	err := updater.initializeDirectories()
	require.NoError(t, err)
	assertDir(t, filepath.Join(tmpDir, binDir))
}

func assertDir(t *testing.T, path string) {
	info, err := os.Stat(path)
	assert.NoError(t, err, "stat should succeed")
	assert.True(t, info.IsDir())
}

func TestMakeRepoPath(t *testing.T) {
	testCases := []struct {
		name     string
		version  string
		platform string
		expected string
	}{
		{platform: "linux", name: "osqueryd", version: "4.6.0", expected: "osqueryd/linux/4.6.0/osqueryd"},
		{platform: "linux", name: "osqueryd", version: "3.3.2", expected: "osqueryd/linux/3.3.2/osqueryd"},
		{platform: "linux-arm64", name: "osqueryd", version: "3.3.2", expected: "osqueryd/linux-arm64/3.3.2/osqueryd"},
		{platform: "macos", name: "osqueryd", version: "4.6.0", expected: "osqueryd/macos/4.6.0/osqueryd"},
		{platform: "macos", name: "osqueryd", version: "3.3.2", expected: "osqueryd/macos/3.3.2/osqueryd"},
		{platform: "macos-app", name: "osqueryd", version: "3.3.2", expected: "osqueryd/macos-app/3.3.2/osqueryd.app.tar.gz"},
		{platform: "windows", name: "osqueryd", version: "4.6.0", expected: "osqueryd/windows/4.6.0/osqueryd.exe"},
		{platform: "windows", name: "osqueryd", version: "3.3.2", expected: "osqueryd/windows/3.3.2/osqueryd.exe"},
	}

	for _, tt := range testCases {
		t.Run(tt.expected, func(t *testing.T) {
			opt := DefaultOptions

			osqueryd := opt.Targets[tt.name]
			osqueryd.Platform = tt.platform
			osqueryd.Channel = tt.version
			osqueryd.TargetFile = filepath.Base(tt.expected)
			opt.Targets[tt.name] = osqueryd

			u := Updater{opt: opt}
			repoPath, err := u.repoPath(tt.name)
			require.NoError(t, err)
			assert.Equal(t, tt.expected, repoPath)
		})
	}
}

func TestLocalTargetPaths(t *testing.T) {
	testCases := []struct {
		info         TargetInfo
		wantPath     string
		wantExecPath string
		wantDirPath  string
	}{
		{
			DesktopWindowsTarget,
			"root/bin/target/windows/stable/fleet-desktop.exe",
			"root/bin/target/windows/stable/fleet-desktop.exe",
			"",
		},
		{
			DesktopLinuxTarget,
			"root/bin/target/linux/stable/desktop.tar.gz",
			"root/bin/target/linux/stable/fleet-desktop/fleet-desktop",
			"root/bin/target/linux/stable/fleet-desktop",
		},
		{
			DesktopLinuxArm64Target,
			"root/bin/target/linux-arm64/stable/desktop.tar.gz",
			"root/bin/target/linux-arm64/stable/fleet-desktop/fleet-desktop",
			"root/bin/target/linux-arm64/stable/fleet-desktop",
		},
		{
			SwiftDialogMacOSTarget,
			"root/bin/target/macos/stable/swiftDialog.app.tar.gz",
			"root/bin/target/macos/stable/Dialog.app/Contents/MacOS/Dialog",
			"root/bin/target/macos/stable/Dialog.app",
		},
	}

	for _, tt := range testCases {
		path, execPath, dirPath := LocalTargetPaths("root", "target", tt.info)
		require.Equal(t, tt.wantPath, path)
		require.Equal(t, tt.wantExecPath, execPath)
		require.Equal(t, tt.wantDirPath, dirPath)
	}
}

type tufServer struct {
	t    *testing.T
	repo *tuf.Repo
	meta tuf.LocalStore

	mu      sync.Mutex
	failing string
	fetched []string
}

func newTUFServer(t *testing.T, files map[string][]byte) *tufServer {
	store := tuf.MemoryStore(nil, files)
	repo, err := tuf.NewRepo(store)
	require.NoError(t, err)
	require.NoError(t, repo.Init(false))
	for _, role := range []string{"root", "targets", "snapshot", "timestamp"} {
		_, err := repo.GenKey(role)
		require.NoError(t, err)
	}
	return &tufServer{t: t, repo: repo, meta: store}
}

func (s *tufServer) publish(target string) {
	require.NoError(s.t, s.repo.AddTarget(target, nil))
	require.NoError(s.t, s.repo.Snapshot())
	require.NoError(s.t, s.repo.Timestamp())
	require.NoError(s.t, s.repo.Commit())
}

func (s *tufServer) setFailing(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failing = name
	s.fetched = nil
}

func (s *tufServer) fetchedFiles() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fetched
}

func (s *tufServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/")
	s.mu.Lock()
	s.fetched = append(s.fetched, name)
	failing := s.failing == name
	s.mu.Unlock()
	if failing {
		http.Error(w, "simulated transient failure", http.StatusServiceUnavailable)
		return
	}
	meta, err := s.meta.GetMeta()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	b, ok := meta[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write(b)
}

func (s *tufServer) rootJSON() string {
	meta, err := s.meta.GetMeta()
	require.NoError(s.t, err)
	return string(meta["root.json"])
}

func TestUpdateMetadataRecoversFromFailedDownload(t *testing.T) {
	const (
		firstTarget  = "osqueryd/macos/stable/osqueryd"
		secondTarget = "orbit/macos/stable/orbit"
	)
	targets := Targets{
		"osqueryd": {Platform: "macos", Channel: "stable", TargetFile: "osqueryd"},
		"orbit":    {Platform: "macos", Channel: "stable", TargetFile: "orbit"},
	}

	for _, synced := range []bool{false, true} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("synced=%t/restart=%t", synced, restart), func(t *testing.T) {
				server := newTUFServer(t, map[string][]byte{firstTarget: []byte("osqueryd"), secondTarget: []byte("orbit")})
				server.publish(firstTarget)
				httpServer := httptest.NewServer(server)
				t.Cleanup(httpServer.Close)

				rootDir := t.TempDir()
				newUpdater := func() *Updater {
					store, err := filestore.New(filepath.Join(rootDir, MetadataFileName))
					require.NoError(t, err)
					u, err := NewUpdater(Options{
						RootDirectory: rootDir,
						ServerURL:     httpServer.URL,
						RootKeys:      server.rootJSON(),
						LocalStore:    store,
						Targets:       targets,
					})
					require.NoError(t, err)
					return u
				}
				u := newUpdater()

				want := "osqueryd"
				if synced {
					require.NoError(t, u.UpdateMetadata())
					_, err := u.Lookup("osqueryd")
					require.NoError(t, err)
					server.publish(secondTarget)
					want = "orbit"
				}

				server.setFailing("snapshot.json")
				require.ErrorContains(t, u.UpdateMetadata(), "503")
				require.Contains(t, server.fetchedFiles(), "snapshot.json")

				server.setFailing("")
				if restart {
					u = newUpdater()
				}
				require.NoError(t, u.UpdateMetadata())
				_, err := u.Lookup(want)
				require.NoError(t, err)
				require.Contains(t, server.fetchedFiles(), "snapshot.json")
			})
		}
	}
}

func TestUpdateMetadataKeepsMatchingSnapshot(t *testing.T) {
	const target = "osqueryd/macos/stable/osqueryd"
	server := newTUFServer(t, map[string][]byte{target: []byte("osqueryd")})
	server.publish(target)
	httpServer := httptest.NewServer(server)
	t.Cleanup(httpServer.Close)

	rootDir := t.TempDir()
	store, err := filestore.New(filepath.Join(rootDir, MetadataFileName))
	require.NoError(t, err)
	u, err := NewUpdater(Options{
		RootDirectory: rootDir,
		ServerURL:     httpServer.URL,
		RootKeys:      server.rootJSON(),
		LocalStore:    store,
		Targets:       Targets{"osqueryd": {Platform: "macos", Channel: "stable", TargetFile: "osqueryd"}},
	})
	require.NoError(t, err)
	require.NoError(t, u.UpdateMetadata())

	// Repositories re-sign the timestamp more often than they publish a snapshot, so a newer
	// timestamp version alone must not trigger a repair.
	require.NoError(t, server.repo.Timestamp())
	require.NoError(t, server.repo.Commit())
	require.NoError(t, u.UpdateMetadata())

	server.setFailing("")
	require.NoError(t, u.UpdateMetadata())
	require.Equal(t, []string{"2.root.json", "timestamp.json"}, server.fetchedFiles())
}

func TestUpdateMetadataRecoversAfterTimestampDeleteError(t *testing.T) {
	const (
		firstTarget  = "osqueryd/macos/stable/osqueryd"
		secondTarget = "orbit/macos/stable/orbit"
	)
	server := newTUFServer(t, map[string][]byte{firstTarget: []byte("osqueryd"), secondTarget: []byte("orbit")})
	server.publish(firstTarget)
	httpServer := httptest.NewServer(server)
	t.Cleanup(httpServer.Close)

	rootDir := t.TempDir()
	metaPath := filepath.Join(rootDir, MetadataFileName)
	store, err := filestore.New(metaPath)
	require.NoError(t, err)
	u, err := NewUpdater(Options{
		RootDirectory: rootDir,
		ServerURL:     httpServer.URL,
		RootKeys:      server.rootJSON(),
		LocalStore:    store,
		Targets: Targets{
			"osqueryd": {Platform: "macos", Channel: "stable", TargetFile: "osqueryd"},
			"orbit":    {Platform: "macos", Channel: "stable", TargetFile: "orbit"},
		},
	})
	require.NoError(t, err)
	require.NoError(t, u.UpdateMetadata())

	server.publish(secondTarget)
	server.setFailing("snapshot.json")
	require.ErrorContains(t, u.UpdateMetadata(), "503")
	server.setFailing("")

	// A directory at the metadata path makes filestore's write fail after it drops timestamp.json from its cache.
	require.NoError(t, os.Remove(metaPath))
	require.NoError(t, os.Mkdir(metaPath, 0o700))
	require.ErrorContains(t, u.UpdateMetadata(), "delete local timestamp.json")
	require.NoError(t, os.Remove(metaPath))

	require.NoError(t, u.UpdateMetadata())
	_, err = u.Lookup("orbit")
	require.NoError(t, err)
	require.Contains(t, server.fetchedFiles(), "snapshot.json")
}
