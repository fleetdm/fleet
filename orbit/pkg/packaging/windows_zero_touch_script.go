package packaging

import (
	"fmt"
	"strings"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
)

// easy-install.cmd's messages that the story doesn't word yet. They're provisional.
const (
	// windowsZeroTouchWrongArchMessage takes the folder's architecture, the device's, and the --arch to build it with.
	windowsZeroTouchWrongArchMessage = "These zero-touch files are for %s computers, but this computer is %s. " +
		"Build them again with --arch=%s, then try again."
	windowsZeroTouchSpecializedMessage = "Windows on this computer was sealed without generalizing it (sysprep /generalize), " +
		"so zero-touch can't be installed this way."
)

// windowsZeroTouchScript returns easy-install.cmd for a folder of arch, with Windows line endings. It runs in WinPE without
// optional components, which has no PowerShell, choice, timeout or findstr, so it uses only cmd, find, reg, diskpart and
// wpeutil.
func windowsZeroTouchScript(arch string) ([]byte, error) {
	var wrongArch string
	switch arch {
	case ArchAmd64:
		wrongArch = fmt.Sprintf(windowsZeroTouchWrongArchMessage, "x64", "Arm", ArchArm64)
	case ArchArm64:
		wrongArch = fmt.Sprintf(windowsZeroTouchWrongArchMessage, "Arm", "x64", ArchAmd64)
	default:
		return nil, fmt.Errorf("unsupported architecture %q", arch)
	}
	s := strings.NewReplacer(
		"{{ppkg}}", windowsZeroTouchPackageFile,
		"{{unattend}}", windowsZeroTouchAnswerFile,
		"{{description}}", constant.WindowsZeroTouchSetupAccountDescription,
		// WinPE's %PROCESSOR_ARCHITECTURE%: AMD64 or ARM64.
		"{{arch}}", strings.ToUpper(arch),
		"{{wrong_arch}}", wrongArch,
		"{{specialized}}", windowsZeroTouchSpecializedMessage,
	).Replace(windowsZeroTouchScriptTemplate)
	return []byte(strings.ReplaceAll(s, "\n", "\r\n")), nil
}

// windowsZeroTouchScriptTemplate checks the files and the architecture first, so nobody picks a drive for nothing. Windows
// applies the package and the answer file only on the first boot of an image sealed for it, which State.ini records, so only
// those drives are offered. The power-off timer runs in the background while pause waits for a key: stock WinPE has no timed
// key wait. It counts the clock's seconds because ping fails in Windows Setup's Shift+F10 prompt, where networking is off.
const windowsZeroTouchScriptTemplate = `@echo off
setlocal EnableExtensions DisableDelayedExpansion
echo Welcome to Fleet's zero-touch installer.
echo.

set "SOURCE=%~dp0"
if not exist "%SOURCE%{{ppkg}}" goto no_files
if not exist "%SOURCE%{{unattend}}" goto no_files
rem WinPE runs only on the device's own architecture.
if /i not "%PROCESSOR_ARCHITECTURE%"=="{{arch}}" goto wrong_arch

rem A drive with a SYSTEM hive has Windows on it. X: is WinPE's own.
set WINDOWS=0
set SPECIALIZED=0
set COUNT=0
for %%D in (C D E F G H I J K L M N O P Q R S T U V W Y Z) do if exist "%%D:\Windows\System32\config\SYSTEM" call :add_drive %%D
if %WINDOWS%==0 goto no_windows
if %COUNT%==0 if not %SPECIALIZED%==0 goto specialized
if %COUNT%==0 goto booted
if %COUNT%==1 (
  set "TARGET=%DRIVE_1%"
  goto copy
)

echo Windows is installed on multiple drives. Which should zero-touch be installed on?
echo list volume> "%TEMP%\fleet-zt-diskpart.txt"
diskpart /s "%TEMP%\fleet-zt-diskpart.txt" > "%TEMP%\fleet-zt-volumes.txt" 2>&1
for /l %%N in (1,1,%COUNT%) do call :show_drive %%N
:ask
set "PICK="
set /p "PICK=Enter a number or the drive letter to select: "
set "TARGET="
for /l %%N in (1,1,%COUNT%) do call :match_drive %%N
if not defined TARGET goto ask
echo.

:copy
echo Copying zero-touch files to the %TARGET%: drive...
set "LOG=%TEMP%\fleet-zt-copy.txt"
set "ANSWER=%TARGET%:\Windows\Panther\Unattend\{{unattend}}"
rem A name per run, so a backup left by another run is never put back.
set "BACKUP=%TEMP%\fleet-zt-answer-%RANDOM%%RANDOM%.xml"
mkdir "%TARGET%:\ProgramData\Microsoft\Provisioning" >nul 2>&1
mkdir "%TARGET%:\Windows\Panther\Unattend" >nul 2>&1
set COPYING_ANSWER=0
copy /y "%SOURCE%{{ppkg}}" "%TARGET%:\ProgramData\Microsoft\Provisioning\{{ppkg}}" > "%LOG%" 2>&1 || goto copy_failed
rem An answer file already there, like an OEM's, is put back if replacing it fails.
if exist "%ANSWER%" copy /y "%ANSWER%" "%BACKUP%" > "%LOG%" 2>&1 || goto copy_failed
set COPYING_ANSWER=1
copy /y "%SOURCE%{{unattend}}" "%ANSWER%" > "%LOG%" 2>&1 || goto copy_failed
del /f /q "%BACKUP%" >nul 2>&1

echo.
echo Success!
echo Powering off in 15 seconds. Press any key to stop this.
rem A name per run, so another run can't remove this one's cancel.
set "CANCEL=X:\fleet-zt-cancel-%RANDOM%%RANDOM%.flag"
start "" /b cmd /q /v:on /c "set N=0&set L=x&for /l %%I in (0,0,1) do (set S=!TIME:~6,2!&if not !S!==!L! (set L=!S!&set /a N=N+1 >nul&if !N! gtr 15 ((if not exist %CANCEL% wpeutil shutdown)&exit)))"
pause >nul
echo.> %CANCEL%
exit /b 0

:no_files
echo Couldn't find zero-touch files. Copy them to the same folder as this script, then try again.
exit /b 1

:wrong_arch
echo {{wrong_arch}}
exit /b 1

:specialized
echo {{specialized}}
exit /b 1

:no_windows
call :count_internal_disks
rem On a localized WinPE, diskpart's output can't be read here: the likelier message is then the better one.
if %ENGLISH%==1 if %INTERNAL%==0 goto no_disk
rem Windows on a drive BitLocker locked can't be found. Windows' error for such a drive names BitLocker.
set "LOCKED="
for %%D in (C D E F G H I J K L M N O P Q R S T U V W Y Z) do if not defined LOCKED call :check_locked %%D
if defined LOCKED goto locked
echo No Windows installation found. Install Windows first, then try again.
exit /b 1

:no_disk
echo No internal drive found. WinPE may be missing the drive's storage driver.
exit /b 1

:booted
echo This computer has already booted in Windows. Zero-touch requires a computer that hasn't been turned on.
exit /b 1

:locked
echo Failed to copy zero-touch files to %LOCKED%:.
type "%TEMP%\fleet-zt-dir.txt"
exit /b 1

:copy_failed
rem One file without the other, including one left by an earlier run, mustn't reach the first boot. An answer file that isn't
rem Fleet's, like an OEM's, is put back: copy /y can fail after emptying it. Putting back a read-only one fails, but it wasn't
rem touched. Fleet's gives the setup account Fleet's description.
del /f /q "%TARGET%:\ProgramData\Microsoft\Provisioning\{{ppkg}}" >nul 2>&1
if %COPYING_ANSWER%==1 if exist "%BACKUP%" copy /y "%BACKUP%" "%ANSWER%" >nul 2>&1
if %COPYING_ANSWER%==1 if not exist "%BACKUP%" del /f /q "%ANSWER%" >nul 2>&1
find "<Description>{{description}}</Description>" "%ANSWER%" >nul 2>&1 && del /f /q "%ANSWER%" >nul 2>&1
del /f /q "%BACKUP%" >nul 2>&1
echo Failed to copy zero-touch files to %TARGET%:.
type "%LOG%"
exit /b 1

:add_drive
set /a WINDOWS+=1
rem Sealed without /generalize: in testing, Windows didn't install fleetd from the package on such an image.
type "%1:\Windows\Setup\State\State.ini" 2>nul | find /i "IMAGE_STATE_SPECIALIZE_RESEAL_TO_OOBE" >nul && set /a SPECIALIZED+=1
call :sealed %1
if errorlevel 1 goto :eof
set /a COUNT+=1
set "DRIVE_%COUNT%=%1"
goto :eof

:check_locked
dir "%1:\" >nul 2> "%TEMP%\fleet-zt-dir.txt"
find "BitLocker" "%TEMP%\fleet-zt-dir.txt" >nul && set "LOCKED=%1"
goto :eof

:sealed
rem The image states that still apply the package and the answer file at the first boot.
type "%1:\Windows\Setup\State\State.ini" 2>nul | find /i "IMAGE_STATE_GENERALIZE_RESEAL_TO_OOBE" >nul
goto :eof

:show_drive
setlocal EnableDelayedExpansion
set "D=!DRIVE_%1!"
set "EDITION=Windows"
set "BUILD=0"
rem An earlier run stopped with Ctrl+C may have left the hive loaded.
reg unload HKLM\FleetZeroTouch >nul 2>&1
reg load HKLM\FleetZeroTouch "!D!:\Windows\System32\config\SOFTWARE" >nul 2>&1 && (
  for /f "tokens=2,*" %%A in ('reg query "HKLM\FleetZeroTouch\Microsoft\Windows NT\CurrentVersion" /v ProductName 2^>nul ^| find "REG_SZ"') do set "EDITION=%%B"
  for /f "tokens=2,*" %%A in ('reg query "HKLM\FleetZeroTouch\Microsoft\Windows NT\CurrentVersion" /v CurrentBuild 2^>nul ^| find "REG_SZ"') do set "BUILD=%%B"
  reg unload HKLM\FleetZeroTouch >nul 2>&1
)
rem Windows 11 still says Windows 10 in ProductName.
if !BUILD! geq 22000 set "EDITION=!EDITION:Windows 10=Windows 11!"
rem diskpart's list volume has fixed columns: the letter at 15, the size at 51.
set "SIZE="
for /f "delims=" %%L in ('type "%TEMP%\fleet-zt-volumes.txt" 2^>nul') do (
  set "LINE=%%L"
  if "!LINE:~2,7!"=="Volume " if not "!LINE:~9,3!"=="###" if /i "!LINE:~15,1!"=="!D!" set "SIZE=!LINE:~51,7!"
)
for /f "tokens=*" %%S in ("!SIZE!") do set "SIZE=%%S"
set "LABEL="
for /f "tokens=5*" %%A in ('vol !D!: 2^>nul ^| find "Volume in drive"') do if "%%A"=="is" set "LABEL=%%B"
set "DETAILS=!EDITION!"
if defined SIZE set "DETAILS=!DETAILS!, !SIZE!"
if defined LABEL set "DETAILS=!DETAILS!, "!LABEL!""
echo   %1. !D!: (!DETAILS!)
endlocal
goto :eof

:match_drive
setlocal EnableDelayedExpansion
set "D=!DRIVE_%1!"
set "M="
if "!PICK!"=="%1" set "M=!D!"
if /i "!PICK!"=="!D!" set "M=!D!"
if /i "!PICK!"=="!D!:" set "M=!D!"
endlocal & if not "%M%"=="" set "TARGET=%M%"
goto :eof

:count_internal_disks
rem A USB drive, like the one this script usually runs from, isn't an internal drive.
set INTERNAL=0
set ENGLISH=0
echo list disk> "%TEMP%\fleet-zt-diskpart.txt"
diskpart /s "%TEMP%\fleet-zt-diskpart.txt" > "%TEMP%\fleet-zt-disks.txt" 2>&1
type "%TEMP%\fleet-zt-disks.txt" | find "Disk ###" >nul && set ENGLISH=1
type "%TEMP%\fleet-zt-disks.txt" | find "There are no fixed disks to show." >nul && set ENGLISH=1
(for /f "tokens=2" %%N in ('type "%TEMP%\fleet-zt-disks.txt" ^| find "  Disk "') do if not "%%N"=="###" (
  echo select disk %%N
  echo detail disk
)) > "%TEMP%\fleet-zt-diskpart.txt"
diskpart /s "%TEMP%\fleet-zt-diskpart.txt" > "%TEMP%\fleet-zt-disks.txt" 2>&1
for /f "tokens=2 delims=:" %%T in ('type "%TEMP%\fleet-zt-disks.txt" ^| find "Type   :"') do call :count_disk %%T
goto :eof

:count_disk
if /i not "%1"=="USB" set /a INTERNAL+=1
goto :eof
`
