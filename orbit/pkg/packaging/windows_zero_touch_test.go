package packaging

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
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
	script, err := os.ReadFile(filepath.Join(folder, windowsZeroTouchScriptFile))
	require.NoError(t, err)
	want, err := windowsZeroTouchScript(ArchArm64)
	require.NoError(t, err)
	assert.Equal(t, want, script)

	// Writing again replaces the generated files and leaves IT's own alone.
	require.NoError(t, os.WriteFile(filepath.Join(folder, "notes.txt"), []byte("mine"), 0o600))
	require.NoError(t, writeWindowsZeroTouchFolder(folder, msi, ArchAmd64))
	second, err := os.ReadFile(filepath.Join(folder, windowsZeroTouchAnswerFile))
	require.NoError(t, err)
	assert.Contains(t, string(second), `processorArchitecture="amd64"`)
	script, err = os.ReadFile(filepath.Join(folder, windowsZeroTouchScriptFile))
	require.NoError(t, err)
	want, err = windowsZeroTouchScript(ArchAmd64)
	require.NoError(t, err)
	assert.Equal(t, want, script)
	password := regexp.MustCompile(`<Value>[^<]+</Value>`)
	require.Regexp(t, password, string(first))
	assert.NotEqual(t, password.FindString(string(first)), password.FindString(string(second)),
		"each folder gets its own setup account password")
	notes, err := os.ReadFile(filepath.Join(folder, "notes.txt"))
	require.NoError(t, err)
	assert.Equal(t, "mine", string(notes))
	entries, err := os.ReadDir(folder)
	require.NoError(t, err)
	assert.Len(t, entries, 4)
}

func TestWindowsZeroTouchScript(t *testing.T) {
	for _, tc := range []struct{ arch, processor, wrongArch string }{
		{ArchAmd64, "AMD64", "These zero-touch files are for x64 computers, but this computer is Arm. Build them again with --arch=arm64"},
		{ArchArm64, "ARM64", "These zero-touch files are for Arm computers, but this computer is x64. Build them again with --arch=amd64"},
	} {
		t.Run(tc.arch, func(t *testing.T) {
			b, err := windowsZeroTouchScript(tc.arch)
			require.NoError(t, err)
			script := string(b)

			// cmd needs CRLF to find labels reliably, and WinPE's console shows only ASCII as written.
			require.True(t, strings.HasSuffix(script, "\r\n"))
			assert.NotContains(t, strings.ReplaceAll(script, "\r\n", ""), "\n")
			assert.NotContains(t, strings.ReplaceAll(script, "\r\n", ""), "\r")
			for i, c := range []byte(script) {
				require.Less(t, c, byte(0x80), "non-ASCII byte at %d", i)
			}
			assert.NotContains(t, script, "{{")
			assert.Contains(t, script, `"%SOURCE%`+windowsZeroTouchPackageFile+`"`)
			assert.Contains(t, script, `"%SOURCE%`+windowsZeroTouchAnswerFile+`"`)

			// WinPE without optional components doesn't have the first four. ping needs networking, which is off in
			// Windows Setup's Shift+F10 prompt.
			for _, tool := range []string{"powershell", "choice", "timeout", "findstr", "ping "} {
				assert.NotContains(t, strings.ToLower(script), tool)
			}

			// The story's messages, then the provisional ones. The drive is %TARGET% in the script, and the drive
			// list is built at run time.
			for _, line := range []string{
				"echo Welcome to Fleet's zero-touch installer.",
				"echo Windows is installed on multiple drives. Which should zero-touch be installed on?",
				`set /p "PICK=Enter a number or the drive letter to select: "`,
				"echo Copying zero-touch files to the %TARGET%: drive...",
				"echo Success!",
				"echo Powering off in 15 seconds. Press any key to stop this.",
				"echo Couldn't find zero-touch files. Copy them to the same folder as this script, then try again.",
				"echo No internal drive found. WinPE may be missing the drive's storage driver.",
				"echo No Windows installation found. Install Windows first, then try again.",
				"echo This computer has already booted in Windows. Zero-touch requires a computer that hasn't been turned on.",
				"echo Failed to copy zero-touch files to %TARGET%:.",
				"echo " + tc.wrongArch + ", then try again.",
				"echo " + windowsZeroTouchSpecializedMessage,
			} {
				assert.Contains(t, script, line+"\r\n")
			}

			// What can be checked without WinPE: the architecture is checked before any drive is read; only drives
			// sealed with /generalize are offered, and the accepted state is in one place; a drive sealed without
			// it gets its own message before "already booted"; a failed copy removes both files, but an answer file
			// that isn't Fleet's is backed up first and put back; a drive BitLocker locked gets the copy error with
			// Windows' own message; diskpart output that isn't English, as on a localized WinPE, doesn't report a
			// missing Windows as a missing drive, but an empty English disk list does.
			lines := strings.Split(script, "\r\n")
			index := func(line string) int {
				i := slices.Index(lines, line)
				require.GreaterOrEqual(t, i, 0, line)
				return i
			}
			assert.Less(t, index(`if /i not "%PROCESSOR_ARCHITECTURE%"=="`+tc.processor+`" goto wrong_arch`),
				slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "for %%D in (C D") }))
			assert.Equal(t, []string{
				":sealed",
				"rem The image states that still apply the package and the answer file at the first boot.",
				`type "%1:\Windows\Setup\State\State.ini" 2>nul | find /i "IMAGE_STATE_GENERALIZE_RESEAL_TO_OOBE" >nul`,
			}, lines[index(":sealed"):][:3])
			assert.Equal(t, 1, strings.Count(script, "IMAGE_STATE_GENERALIZE_RESEAL_TO_OOBE"))
			assert.Equal(t, []string{"call :sealed %1", "if errorlevel 1 goto :eof"}, lines[index("call :sealed %1"):][:2])
			assert.Contains(t, script, `find /i "IMAGE_STATE_SPECIALIZE_RESEAL_TO_OOBE" >nul && set /a SPECIALIZED+=1`+"\r\n")
			assert.Less(t, index("if %COUNT%==0 if not %SPECIALIZED%==0 goto specialized"), index("if %COUNT%==0 goto booted"))
			assert.Equal(t, 3, strings.Count(script, `" > "%LOG%" 2>&1 || goto copy_failed`+"\r\n"))
			assert.Contains(t, lines, `set "ANSWER=%TARGET%:\Windows\Panther\Unattend\`+windowsZeroTouchAnswerFile+`"`)
			assert.Contains(t, lines, `set "BACKUP=%TEMP%\fleet-zt-answer-%RANDOM%%RANDOM%.xml"`)
			backup := `if exist "%ANSWER%" copy /y "%ANSWER%" "%BACKUP%" > "%LOG%" 2>&1 || goto copy_failed`
			assert.Equal(t, []string{backup, "set COPYING_ANSWER=1"}, lines[index(backup):][:2])
			assert.Equal(t, `del /f /q "%BACKUP%" >nul 2>&1`, lines[index(`copy /y "%SOURCE%`+windowsZeroTouchAnswerFile+`" "%ANSWER%" > "%LOG%" 2>&1 || goto copy_failed`)+1])
			assert.Equal(t, []string{
				`del /f /q "%TARGET%:\ProgramData\Microsoft\Provisioning\` + windowsZeroTouchPackageFile + `" >nul 2>&1`,
				`if %COPYING_ANSWER%==1 if exist "%BACKUP%" copy /y "%BACKUP%" "%ANSWER%" >nul 2>&1`,
				`if %COPYING_ANSWER%==1 if not exist "%BACKUP%" del /f /q "%ANSWER%" >nul 2>&1`,
				`find "<Description>` + constant.WindowsZeroTouchSetupAccountDescription + `</Description>" "%ANSWER%" >nul 2>&1 && ` +
					`del /f /q "%ANSWER%" >nul 2>&1`,
				`del /f /q "%BACKUP%" >nul 2>&1`,
				"echo Failed to copy zero-touch files to %TARGET%:.",
			}, lines[index(":copy_failed")+4:][:6])
			// A locked USB drive mustn't hide a missing storage driver, and the message is the first locked drive's.
			assert.Less(t, index("if %ENGLISH%==1 if %INTERNAL%==0 goto no_disk"), index("if defined LOCKED goto locked"))
			assert.Contains(t, lines,
				"for %%D in (C D E F G H I J K L M N O P Q R S T U V W Y Z) do if not defined LOCKED call :check_locked %%D")
			assert.Equal(t, []string{":locked", "echo Failed to copy zero-touch files to %LOCKED%:.", `type "%TEMP%\fleet-zt-dir.txt"`},
				lines[index(":locked"):][:3])
			assert.Equal(t, []string{
				":check_locked",
				`dir "%1:\" >nul 2> "%TEMP%\fleet-zt-dir.txt"`,
				`find "BitLocker" "%TEMP%\fleet-zt-dir.txt" >nul && set "LOCKED=%1"`,
			}, lines[index(":check_locked"):][:3])
			assert.Contains(t, lines, "if %ENGLISH%==1 if %INTERNAL%==0 goto no_disk")
			assert.Less(t, index("set ENGLISH=0"), index(`type "%TEMP%\fleet-zt-disks.txt" | find "There are no fixed disks to show." >nul && set ENGLISH=1`))
			assert.Less(t, index("set COPYING_ANSWER=0"), index("set COPYING_ANSWER=1"))
			assert.True(t, strings.HasPrefix(lines[index("set COPYING_ANSWER=1")+1], `copy /y "%SOURCE%`+windowsZeroTouchAnswerFile+`"`))
			assert.Less(t, index(`reg unload HKLM\FleetZeroTouch >nul 2>&1`), slices.IndexFunc(lines, func(l string) bool {
				return strings.HasPrefix(l, `reg load HKLM\FleetZeroTouch`)
			}))
			cancel := `set "CANCEL=X:\fleet-zt-cancel-%RANDOM%%RANDOM%.flag"`
			timer := `start "" /b cmd /q /v:on /c "set N=0&set L=x&for /l %%I in (0,0,1) do (set S=!TIME:~6,2!&if not !S!==!L! ` +
				`(set L=!S!&set /a N=N+1 >nul&if !N! gtr 15 ((if not exist %CANCEL% wpeutil shutdown)&exit)))"`
			assert.Equal(t, []string{cancel, timer, "pause >nul", "echo.> %CANCEL%"}, lines[index(cancel):][:4])
		})
	}

	_, err := windowsZeroTouchScript("386")
	require.Error(t, err)
}
