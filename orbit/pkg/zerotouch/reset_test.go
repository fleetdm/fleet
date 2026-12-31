package zerotouch

import (
	"encoding/xml"
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	"github.com/stretchr/testify/require"
)

var (
	resetPasswordRegexp = regexp.MustCompile(`<Value>([A-Za-z0-9_!-]+)</Value>`)
	updateGolden        = flag.Bool("update", false, "update the golden files of this package's tests")
)

func TestResetAnswerFile(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			b, err := resetAnswerFile(arch, "c2VjcmV0_-aA1!")
			require.NoError(t, err)
			golden := filepath.Join("testdata", "reset-unattend-"+arch+".xml")
			if *updateGolden {
				require.NoError(t, os.WriteFile(golden, b, 0o644))
			}
			want, err := os.ReadFile(golden)
			require.NoError(t, err)
			require.Equal(t, string(want), string(b))
			s := string(b)
			require.Contains(t, s, resetMarker)
			require.NotContains(t, s, "{{")
			require.Equal(t, 2, strings.Count(s, `processorArchitecture="`+arch+`"`))
			// fleetd finds and retires the setup account by its name and description.
			require.Contains(t, s, "<Name>"+SetupAccountName+"</Name><Description>"+SetupAccountDescription+"</Description>"+
				"<Group>Administrators</Group><Password><Value>c2VjcmV0_-aA1!</Value>")

			var doc struct {
				Settings []struct {
					Pass       string `xml:"pass,attr"`
					Components []struct {
						Commands []struct {
							Order int    `xml:"Order"`
							Path  string `xml:"Path"`
						} `xml:"RunSynchronous>RunSynchronousCommand"`
					} `xml:"component"`
				} `xml:"settings"`
			}
			require.NoError(t, xml.Unmarshal(b, &doc))
			require.Len(t, doc.Settings, 2)
			require.Equal(t, "specialize", doc.Settings[0].Pass)
			require.Equal(t, "oobeSystem", doc.Settings[1].Pass)
			commands := doc.Settings[0].Components[0].Commands
			require.Len(t, commands, 4)
			for i, c := range commands {
				require.Equal(t, i+1, c.Order)
				// Windows checks the decoded command, and a longer one makes the reset fail for good.
				require.LessOrEqual(t, len(c.Path), maxRunSynchronousPath, c.Path)
			}
			require.Contains(t, commands[3].Path, resetDir+`\`+resetScriptName)
		})
	}

	_, err := resetAnswerFile("386", "c2VjcmV0aA1-")
	require.Error(t, err)
	_, err = resetAnswerFile("amd64", "a</Value><x>")
	require.Error(t, err, "not escaped, so only base64 goes in")
}

func TestResetScripts(t *testing.T) {
	require.Contains(t, resetScript, resetDir+`\`+resetInstallerName)
	require.Contains(t, resetInstaller, resetDir+`\`+resetMSIName)
	// Only "sc create" starts the installer in specialize. The installer keeps retrying, and keeps the answer file, whose password
	// is the way in if fleetd never comes back.
	require.NotContains(t, resetScript, "schtasks")
	// Before the MSI installs the same file, Windows has opened its setup pages.
	require.Contains(t, resetScript, `$tag = Join-Path $env:windir 'Setup\Scripts\DisableCMDRequest.TAG'`)
	require.Contains(t, resetScript, "New-Item -ItemType File -Force -Path $tag")
	// Without the service, fleetd never comes back, so a file that can't be written doesn't stop the script.
	require.Contains(t, resetScript, "$ErrorActionPreference = 'Continue'")
	require.Contains(t, resetInstaller, "$installed = $code -eq 0 -or $code -eq 3010 -or $code -eq 1638")
	// fleetd installed by the package Fleet's Reset reapplies makes msiexec's repair fail, which must not keep the installer.
	require.Contains(t, resetInstaller,
		"if (-not $installed -and $code -ne 1618 -and (Get-Service -Name '"+constant.SystemServiceName+"' -ErrorAction SilentlyContinue)) {")
	require.Less(t, strings.Index(resetInstaller, "Get-Service -Name"), strings.Index(resetInstaller, "if ($installed) {"))
	require.NotContains(t, resetInstaller, resetAnswerName)
	// The log copy goes at the first boot after the reset, before the install, which may fail until a later boot while someone
	// can already sign in. Only the one known file.
	first := strings.Index(resetInstaller, "$first = -not (Test-Path -LiteralPath $log)")
	require.NotEqual(t, -1, first)
	removal := strings.Index(resetInstaller, "Remove-Item -LiteralPath $copy")
	firstLog := strings.Index(resetInstaller, "\nL ")
	require.Less(t, first, removal)
	require.Less(t, removal, firstLog, "the log is created by the first line it gets, so the cleanup comes before it")
	require.Contains(t, resetInstaller, `$copy = 'C:\Windows\Logs\PBR\Panther\Unattend.xml'`)
	require.Contains(t, resetInstaller, "if ($first) {")
	require.Contains(t, resetInstaller,
		"(Get-Item -LiteralPath $_ -Force -ErrorAction Stop).Attributes -band [IO.FileAttributes]::ReparsePoint }")
	require.Contains(t, resetInstaller, `$cleanup = "kept, $($links -join ', ') is a link"`)
	require.Less(t, removal, strings.Index(resetInstaller, "msiexec"))
	require.NotContains(t, resetInstaller, "-Recurse")
	// Single-quoted in the installer.
	require.NotContains(t, constant.WindowsZeroTouchResetMarker+SetupAccountDescription, "'")
	// They go in the answer file unescaped.
	require.NotContains(t, SetupAccountName+SetupAccountDescription, "<")
	require.NotContains(t, SetupAccountName+SetupAccountDescription, "&")
}

type fakeResetSystem struct {
	emulated    bool
	emulatedErr error
	msi         string
	msiErr      error
	protected   []string
	protectErr  error
	created     []string
	untrusted   []string
	// untrustedLater are trusted at their first owner check only.
	untrustedLater  []string
	ownerChecks     map[string]int
	ownerUnreadable []string
	// installerRemovals counts the calls to RemoveResetInstaller.
	installerRemovals int
	removeErr         error
}

func (s *fakeResetSystem) RunsEmulated() (bool, error)       { return s.emulated, s.emulatedErr }
func (s *fakeResetSystem) InstallerPackage() (string, error) { return s.msi, s.msiErr }

// ProtectDir makes Administrators the owner, as on Windows.
func (s *fakeResetSystem) ProtectDir(dir string) error {
	s.protected = append(s.protected, dir)
	if s.protectErr == nil {
		s.untrusted = slices.DeleteFunc(s.untrusted, func(d string) bool { return d == dir })
	}
	return s.protectErr
}
func (s *fakeResetSystem) CreateProtectedDir(dir string) error {
	s.created = append(s.created, dir)
	return os.Mkdir(dir, 0o700)
}
func (s *fakeResetSystem) TrustedOwner(path string) (bool, error) {
	if s.ownerChecks == nil {
		s.ownerChecks = map[string]int{}
	}
	s.ownerChecks[path]++
	if slices.Contains(s.ownerUnreadable, path) {
		return false, errors.New("access denied")
	}
	if slices.Contains(s.untrustedLater, path) && s.ownerChecks[path] > 1 {
		return false, nil
	}
	return !slices.Contains(s.untrusted, path), nil
}
func (s *fakeResetSystem) RemoveResetInstaller() error {
	s.installerRemovals++
	return s.removeErr
}

func TestArmReset(t *testing.T) {
	newMSI := func(t *testing.T) string {
		msi := filepath.Join(t.TempDir(), "2c33.msi")
		require.NoError(t, os.WriteFile(msi, []byte("msi v1"), 0o600))
		return msi
	}
	msi := newMSI(t)
	armedWith := func(t *testing.T, got map[string]string, msiContent string) string {
		m := resetPasswordRegexp.FindStringSubmatch(got[resetAnswerName])
		require.NotNil(t, m)
		answerFile, err := resetAnswerFile(runtime.GOARCH, m[1])
		require.NoError(t, err)
		require.Equal(t, map[string]string{
			resetAnswerName:    string(answerFile),
			resetScriptName:    resetScript,
			resetInstallerName: resetInstaller,
			resetMSIName:       msiContent,
		}, got)
		return m[1]
	}
	files := func(dir string) map[string]string {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return map[string]string{}
		}
		require.NoError(t, err)
		got := map[string]string{}
		for _, e := range entries {
			b, err := os.ReadFile(filepath.Join(dir, e.Name()))
			require.NoError(t, err)
			got[e.Name()] = string(b)
		}
		return got
	}

	t.Run("arms then follows a new MSI then disarms", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "AutoApply")
		sys := &fakeResetSystem{msi: msi}
		require.NoError(t, armResetIn(dir, true, sys))
		password := armedWith(t, files(dir), "msi v1")
		require.Equal(t, []string{dir}, sys.created)

		// IT deployed a newer zero-touch MSI. Each start writes a new password.
		require.NoError(t, os.WriteFile(msi, []byte("msi v2"), 0o600))
		require.NoError(t, armResetIn(dir, true, sys))
		require.NotEqual(t, password, armedWith(t, files(dir), "msi v2"))

		// Each device gets its own password.
		other := filepath.Join(t.TempDir(), "AutoApply")
		require.NoError(t, armResetIn(other, true, sys))
		require.NotEqual(t, password, armedWith(t, files(other), "msi v2"))

		// A regular fleetd installed over it. The service a reset may have left goes too, but only where fleetd's files were.
		require.NoError(t, armResetIn(dir, false, sys))
		require.Empty(t, files(dir))
		require.Equal(t, 1, sys.installerRemovals)
		require.NoError(t, armResetIn(dir, false, sys))
		require.Equal(t, 1, sys.installerRemovals)
	})

	t.Run("never leaves the answer file without the MSI", func(t *testing.T) {
		empty := filepath.Join(t.TempDir(), "empty.msi")
		require.NoError(t, os.WriteFile(empty, nil, 0o600))
		for name, sys := range map[string]*fakeResetSystem{
			"no installer package":    {msiErr: errors.New("product not found")},
			"installer package gone":  {msi: filepath.Join(t.TempDir(), "missing.msi")},
			"installer package empty": {msi: empty},
		} {
			t.Run(name, func(t *testing.T) {
				msi := newMSI(t)
				dir := filepath.Join(t.TempDir(), "AutoApply")
				require.Error(t, armResetIn(dir, true, sys))
				require.Empty(t, files(dir))

				// Files from an earlier start are whole, so they stay, with a new password.
				require.NoError(t, armResetIn(dir, true, &fakeResetSystem{msi: msi}))
				password := armedWith(t, files(dir), "msi v1")
				require.Error(t, armResetIn(dir, true, sys))
				require.NotEqual(t, password, armedWith(t, files(dir), "msi v1"))
			})
		}
	})

	t.Run("no new password where the directory can't be protected", func(t *testing.T) {
		msi := newMSI(t)
		dir := filepath.Join(t.TempDir(), "AutoApply")
		require.NoError(t, armResetIn(dir, true, &fakeResetSystem{msi: msi}))
		password := armedWith(t, files(dir), "msi v1")
		require.Error(t, armResetIn(dir, true, &fakeResetSystem{msi: msi, protectErr: errors.New("access denied")}))
		require.Equal(t, password, armedWith(t, files(dir), "msi v1"))
	})

	t.Run("x64 package on Arm", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "AutoApply")
		require.NoError(t, armResetIn(dir, true, &fakeResetSystem{msi: msi}))
		require.NoError(t, armResetIn(dir, true, &fakeResetSystem{msi: msi, emulated: true}))
		require.Empty(t, files(dir))
	})

	t.Run("processor check failed", func(t *testing.T) {
		// As in Decide, which goes on with zero-touch.
		msi := newMSI(t)
		dir := filepath.Join(t.TempDir(), "AutoApply")
		require.NoError(t, armResetIn(dir, true, &fakeResetSystem{msi: msi, emulatedErr: errors.New("no api")}))
		armedWith(t, files(dir), "msi v1")
	})

	t.Run("keeps the MSI while the answer file can't be read", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "AutoApply")
		require.NoError(t, armResetIn(dir, true, &fakeResetSystem{msi: msi}))
		answer := filepath.Join(dir, resetAnswerName)
		require.NoError(t, os.Remove(answer))
		require.NoError(t, os.Mkdir(answer, 0o700))
		require.Error(t, armResetIn(dir, false, &fakeResetSystem{msi: msi}))
		require.Error(t, disarmReset(dir, &fakeResetSystem{}))
		require.FileExists(t, filepath.Join(dir, resetMSIName))
	})

	t.Run("disarming removes unfinished writes", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "AutoApply")
		require.NoError(t, armResetIn(dir, true, &fakeResetSystem{msi: msi}))
		for _, name := range []string{resetAnswerName, resetMSIName} {
			require.NoError(t, os.WriteFile(filepath.Join(dir, name+".tmp"), nil, 0o600))
		}
		require.NoError(t, armResetIn(dir, false, &fakeResetSystem{msi: msi}))
		require.Empty(t, files(dir))
	})

	t.Run("removes the installer service before its files", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "AutoApply")
		sys := &fakeResetSystem{msi: msi}
		require.NoError(t, armResetIn(dir, true, sys))
		sys.removeErr = errors.New("access denied")
		require.Error(t, armResetIn(dir, false, sys))
		got := files(dir)
		require.NotContains(t, got, resetAnswerName)
		require.Contains(t, got, resetInstallerName)
		sys.removeErr = nil
		require.NoError(t, armResetIn(dir, false, sys))
		require.Empty(t, files(dir))
		require.Equal(t, 2, sys.installerRemovals)
	})

	t.Run("needs real directories", func(t *testing.T) {
		for _, linkParent := range []bool{false, true} {
			root, target := t.TempDir(), t.TempDir()
			dir := filepath.Join(root, "Recovery", "AutoApply")
			if linkParent {
				require.NoError(t, os.Symlink(target, filepath.Dir(dir)))
			} else {
				require.NoError(t, os.MkdirAll(filepath.Dir(dir), 0o700))
				require.NoError(t, os.Symlink(target, dir))
			}
			sys := &fakeResetSystem{msi: msi}
			require.ErrorIs(t, armResetIn(dir, true, sys), errResetDirRefused)
			require.NoError(t, armResetIn(dir, false, sys))
			require.NoError(t, armResetIn(dir, true, &fakeResetSystem{msi: msi, emulated: true}), "x64 package on Arm")
			require.Empty(t, files(target))
			require.Empty(t, sys.protected)
		}
	})

	t.Run("creates missing directories protected", func(t *testing.T) {
		parent := filepath.Join(t.TempDir(), "Recovery")
		dir := filepath.Join(parent, "AutoApply")
		sys := &fakeResetSystem{msi: msi}
		require.NoError(t, armResetIn(dir, true, sys))
		require.Equal(t, []string{parent, dir}, sys.created)
		require.Empty(t, sys.protected)
		require.NotEmpty(t, files(dir))
		require.NoError(t, armResetIn(dir, true, sys))
		require.Equal(t, []string{dir}, sys.protected, "only fleetd's own directory is limited again")
	})

	t.Run("uses existing directories only with a trusted owner", func(t *testing.T) {
		for _, untrustedParent := range []bool{true, false} {
			for _, noPackage := range []bool{false, true} {
				parent := filepath.Join(t.TempDir(), "Recovery")
				dir := filepath.Join(parent, "AutoApply")
				require.NoError(t, os.MkdirAll(dir, 0o700))
				require.NoError(t, armResetIn(dir, true, &fakeResetSystem{msi: msi}))
				before := files(dir)

				sys := &fakeResetSystem{msi: msi, untrusted: []string{dir}}
				if untrustedParent {
					sys.untrusted = []string{parent}
				}
				if noPackage {
					sys.msiErr = errors.New("product not found")
				}
				// Twice: nothing may change who owns the folder in between.
				for range 2 {
					require.ErrorIs(t, armResetIn(dir, true, sys), errResetDirRefused)
					require.NoError(t, armResetIn(dir, false, sys))
				}
				require.Equal(t, before, files(dir))
				require.Empty(t, sys.protected)
				require.Zero(t, sys.installerRemovals)
			}
		}

		dir := filepath.Join(t.TempDir(), "AutoApply")
		require.NoError(t, armResetIn(dir, true, &fakeResetSystem{msi: msi}))
		before := files(dir)
		sys := &fakeResetSystem{msi: msi, untrustedLater: []string{dir}}
		require.ErrorIs(t, armResetIn(dir, true, sys), errResetDirRefused, "owner changed after the first look")
		require.Equal(t, before, files(dir))
		require.Empty(t, sys.protected)

		sys = &fakeResetSystem{msi: msi, ownerUnreadable: []string{filepath.Dir(dir)}}
		require.ErrorIs(t, armResetIn(dir, true, sys), errResetDirRefused, "parent's owner can't be read")
		require.NoError(t, armResetIn(dir, false, sys))
		require.Equal(t, before, files(dir))
		require.Empty(t, sys.protected)
		require.Zero(t, sys.installerRemovals)
	})

	t.Run("replaces matching files only without a trusted owner", func(t *testing.T) {
		msi := newMSI(t)
		dir := filepath.Join(t.TempDir(), "AutoApply")
		require.NoError(t, armResetIn(dir, true, &fakeResetSystem{msi: msi}))
		names := []string{resetMSIName, resetScriptName, resetInstallerName}
		stat := func() map[string]os.FileInfo {
			got := map[string]os.FileInfo{}
			for _, name := range names {
				fi, err := os.Stat(filepath.Join(dir, name))
				require.NoError(t, err)
				got[name] = fi
			}
			return got
		}
		before := stat()
		require.NoError(t, armResetIn(dir, true, &fakeResetSystem{msi: msi}))
		kept := stat()
		for _, name := range names {
			require.True(t, os.SameFile(before[name], kept[name]), name)
		}

		for _, owner := range []string{"untrusted", "unreadable"} {
			sys := &fakeResetSystem{msi: msi}
			for _, name := range names {
				if owner == "untrusted" {
					sys.untrusted = append(sys.untrusted, filepath.Join(dir, name))
				} else {
					sys.ownerUnreadable = append(sys.ownerUnreadable, filepath.Join(dir, name))
				}
			}
			require.NoError(t, armResetIn(dir, true, sys))
			armedWith(t, files(dir), "msi v1")
			replaced := stat()
			for _, name := range names {
				require.False(t, os.SameFile(kept[name], replaced[name]), owner+" "+name)
			}
			kept = replaced
		}

		// Without the installer package, such files aren't kept as they are, any one of them.
		for _, name := range names {
			dir := filepath.Join(t.TempDir(), "AutoApply")
			require.NoError(t, armResetIn(dir, true, &fakeResetSystem{msi: msi}))
			sys := &fakeResetSystem{msiErr: errors.New("product not found"), untrusted: []string{filepath.Join(dir, name)}}
			require.Error(t, armResetIn(dir, true, sys))
			require.Empty(t, files(dir), name)
			require.Empty(t, sys.protected, name)
			require.Equal(t, 1, sys.installerRemovals, name)
		}
	})

	t.Run("writes temporary files new", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "AutoApply")
		require.NoError(t, os.MkdirAll(dir, 0o700))
		// Read-only, so reusing it fails; Windows doesn't let os.Remove delete a read-only file.
		mode := os.FileMode(0o400)
		if runtime.GOOS == "windows" {
			mode = 0o600
		}
		for _, name := range []string{resetMSIName, resetScriptName, resetInstallerName, resetAnswerName} {
			require.NoError(t, os.WriteFile(filepath.Join(dir, name+".tmp"), []byte("old"), mode))
		}
		require.NoError(t, armResetIn(dir, true, &fakeResetSystem{msi: msi}))
		for name := range files(dir) {
			require.NotEqual(t, ".tmp", filepath.Ext(name))
		}
	})

	t.Run("follows the saved decision", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "AutoApply")
		sys := &fakeResetSystem{msi: msi}
		require.NoError(t, armResetIn(dir, true, sys))
		armed := files(dir)
		require.NotEmpty(t, armed)

		root := t.TempDir()
		require.NoError(t, armResetFor(root, dir, true, sys))
		require.Equal(t, armed, files(dir), "no decision yet")
		require.NoError(t, os.MkdirAll(filepath.Join(root, dirName), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(root, dirName, stateFile), []byte("{"), 0o600))
		require.NoError(t, armResetFor(root, dir, true, sys))
		require.Equal(t, armed, files(dir), "unreadable decision")
		require.Zero(t, sys.installerRemovals)

		require.NoError(t, writeJSON(filepath.Join(root, dirName, stateFile), State{Phase: PhaseDone, Finished: true}))
		require.NoError(t, armResetFor(root, dir, true, sys))
		rearmed := files(dir)
		require.Len(t, rearmed, len(armed), "set up with zero-touch")
		for name := range armed {
			require.Contains(t, rearmed, name)
		}
		require.NoError(t, armResetFor(root, dir, false, sys))
		require.Empty(t, files(dir), "a regular fleetd")

		require.NoError(t, armResetIn(dir, true, sys))
		require.NoError(t, writeJSON(filepath.Join(root, dirName, stateFile), State{Phase: PhaseInactive}))
		require.NoError(t, armResetFor(root, dir, true, sys))
		require.Empty(t, files(dir), "not set up with zero-touch")
	})

	t.Run("leaves an answer file it didn't write alone", func(t *testing.T) {
		for _, requested := range []bool{true, false} {
			dir := filepath.Join(t.TempDir(), "AutoApply")
			sys := &fakeResetSystem{msi: msi}
			require.NoError(t, armResetIn(dir, true, sys))
			// IT replaced fleetd's answer file: fleetd's other files go, once.
			require.NoError(t, os.WriteFile(filepath.Join(dir, resetAnswerName), []byte("<unattend/>"), 0o600))
			for range 2 {
				require.NoError(t, armResetIn(dir, requested, sys))
				require.Equal(t, map[string]string{resetAnswerName: "<unattend/>"}, files(dir))
			}
			require.Equal(t, 1, sys.installerRemovals)
		}
	})
}
