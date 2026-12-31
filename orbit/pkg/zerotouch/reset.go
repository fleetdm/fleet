package zerotouch

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	"github.com/rs/zerolog/log"
)

// Windows copies an answer file in C:\Recovery\AutoApply into its setup again after a reset, and runs its specialize pass. fleetd
// writes one there, with two scripts and its own MSI, so a reset device goes through zero-touch again.
const (
	resetDir           = `C:\Recovery\AutoApply`
	resetAnswerName    = "unattend.xml"
	resetScriptName    = "zt-reset.ps1"
	resetInstallerName = "zt-install.ps1"
	resetMSIName       = "zt-fleetd.msi"
	// Windows doesn't offer a command prompt with Shift+F10 in setup while this file exists in Windows' folder.
	disableCmdRequestTag = `Setup\Scripts\DisableCMDRequest.TAG`
	// resetMarker identifies the answer file fleetd wrote, so it never replaces or removes one IT put there.
	resetMarker = "<!-- " + constant.WindowsZeroTouchResetMarker + " -->"
	// maxRunSynchronousPath is Windows setup's limit on a RunSynchronous command. A longer one makes the answer file invalid, and
	// a reset with an invalid answer file fails for good.
	maxRunSynchronousPath = 259
)

// ResetSystem is what ArmReset needs from Windows.
type ResetSystem interface {
	// RunsEmulated reports whether fleetd is an x64 build running on an Arm device.
	RunsEmulated() (bool, error)
	// InstallerPackage returns the MSI that installed fleetd, as Windows Installer keeps it.
	InstallerPackage() (string, error)
	// ProtectDir limits dir to SYSTEM and Administrators.
	ProtectDir(dir string) error
	// CreateProtectedDir creates dir already limited to SYSTEM and Administrators. It fails if dir exists.
	CreateProtectedDir(dir string) error
	// TrustedOwner reports whether path belongs to SYSTEM, Administrators or TrustedInstaller.
	TrustedOwner(path string) (bool, error)
	// RemoveResetInstaller deletes the service a reset creates to install fleetd, if it's there.
	RemoveResetInstaller() error
}

// ArmReset runs at each fleetd start. A zero-touch fleetd on a device zero-touch set up keeps the files that bring it back to
// zero-touch after a reset, also once setup is over. Otherwise fleetd's files are removed: a regular fleetd, or an x64 package on
// Arm, which wouldn't run zero-touch after the reset either and would leave nobody able to sign in. Without a saved decision, as
// after a failed first start, the files stay as they are: the next start decides again, and may need the ones a reset left.
func ArmReset(rootDir string, requested bool, sys ResetSystem) error {
	return armResetFor(rootDir, resetDir, requested, sys)
}

func armResetFor(rootDir, dir string, requested bool, sys ResetSystem) error {
	setUp, known := SetUpWithZeroTouch(rootDir)
	if !known {
		log.Info().Msg("windows zero-touch: no decision saved, leaving the reset files as they are")
		return nil
	}
	return armResetIn(dir, requested && setUp, sys)
}

// errResetDirRefused marks a folder fleetd doesn't use: nothing in it is protected, written or removed.
var errResetDirRefused = errors.New("not using it")

func armResetIn(dir string, requested bool, sys ResetSystem) error {
	if requested {
		// As in Decide: only Windows on Arm emulates x64, and it always has the API behind this check.
		emulated, err := sys.RunsEmulated()
		if err != nil {
			log.Warn().Err(err).Msg("windows zero-touch: check the device's processor")
		}
		requested = !emulated
	}
	if err := checkResetDirs(dir, sys); err != nil {
		// A fleetd that keeps no files has nothing to do in a folder it doesn't use.
		if !requested && errors.Is(err, errResetDirRefused) {
			return nil
		}
		return err
	}
	existing, err := os.ReadFile(filepath.Join(dir, resetAnswerName))
	switch {
	case err == nil && !bytes.Contains(existing, []byte(resetMarker)):
		if requested {
			log.Info().Str("dir", dir).Msg("windows zero-touch: IT's answer file is there, so a reset won't run zero-touch")
		}
		return disarmReset(dir, sys)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("read the reset answer file: %w", err)
	}
	if !requested {
		return disarmReset(dir, sys)
	}
	if err := armReset(dir, sys); err != nil {
		if errors.Is(err, errResetDirRefused) {
			return err
		}
		// Files from an earlier start still install fleetd after a reset; a write is a rename, so each one is whole. The answer
		// file still gets a new password, only into a directory that's still protected.
		if armed(dir, sys) {
			err = fmt.Errorf("update the files for a reset: %w", err)
			if perr := sys.ProtectDir(dir); perr != nil {
				return errors.Join(err, fmt.Errorf("protect %s: %w", dir, perr))
			}
			return errors.Join(err, writeResetAnswerFile(dir, sys))
		}
		// A reset must never find the answer file without the MSI it installs.
		return errors.Join(err, disarmReset(dir, sys))
	}
	return nil
}

// armed reports whether dir holds fleetd's answer file with everything it runs, each with a trusted owner.
func armed(dir string, sys ResetSystem) bool {
	answer, err := os.ReadFile(filepath.Join(dir, resetAnswerName))
	if err != nil || !bytes.Contains(answer, []byte(resetMarker)) {
		return false
	}
	for _, name := range []string{resetScriptName, resetInstallerName, resetMSIName} {
		path := filepath.Join(dir, name)
		if fi, err := os.Stat(path); err != nil || fi.Size() == 0 || !trustedFile(path, sys) {
			return false
		}
	}
	return true
}

func armReset(dir string, sys ResetSystem) error {
	msi, err := sys.InstallerPackage()
	if err != nil {
		return fmt.Errorf("find the MSI that installed fleetd: %w", err)
	}
	if err := useResetDir(filepath.Dir(dir), false, sys); err != nil {
		return err
	}
	if err := useResetDir(dir, true, sys); err != nil {
		return err
	}
	if err := copyIfChanged(msi, filepath.Join(dir, resetMSIName), sys); err != nil {
		return fmt.Errorf("keep fleetd's MSI: %w", err)
	}
	if err := writeIfChanged(filepath.Join(dir, resetScriptName), []byte(resetScript), sys); err != nil {
		return err
	}
	if err := writeIfChanged(filepath.Join(dir, resetInstallerName), []byte(resetInstaller), sys); err != nil {
		return err
	}
	// Last: until it's there, a reset goes through Windows' own setup pages.
	return writeResetAnswerFile(dir, sys)
}

// checkResetDirs checks the folder and its parent where they exist: each has to be a real directory that belongs to SYSTEM,
// Administrators or TrustedInstaller.
func checkResetDirs(dir string, sys ResetSystem) error {
	for _, d := range []string{filepath.Dir(dir), dir} {
		fi, err := os.Lstat(d)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return err
		case fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0:
			return fmt.Errorf("%s is a link, %w", d, errResetDirRefused)
		}
		if err := checkResetDirOwner(d, sys); err != nil {
			return err
		}
	}
	return nil
}

func checkResetDirOwner(dir string, sys ResetSystem) error {
	trusted, err := sys.TrustedOwner(dir)
	if err != nil {
		return fmt.Errorf("check the owner of %s: %w, %w", dir, err, errResetDirRefused)
	}
	if !trusted {
		return fmt.Errorf("%s doesn't belong to SYSTEM, Administrators or TrustedInstaller, %w", dir, errResetDirRefused)
	}
	return nil
}

// useResetDir creates dir limited to SYSTEM and Administrators, or uses the one there if it belongs to SYSTEM, Administrators or
// TrustedInstaller. fleetd's own folder is limited again at each start; its parent keeps its permissions.
func useResetDir(dir string, own bool, sys ResetSystem) error {
	_, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := sys.CreateProtectedDir(dir); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
		return nil
	case err != nil:
		return err
	}
	if err := checkResetDirOwner(dir, sys); err != nil {
		return err
	}
	if own {
		if err := sys.ProtectDir(dir); err != nil {
			return fmt.Errorf("protect %s: %w", dir, err)
		}
	}
	return nil
}

// trustedFile reports whether path belongs to SYSTEM, Administrators or TrustedInstaller. If that can't be read, it doesn't.
func trustedFile(path string, sys ResetSystem) bool {
	trusted, err := sys.TrustedOwner(path)
	return err == nil && trusted
}

// createTemp creates path's temporary file new, removing one left from an earlier start.
func createTemp(path string) (string, *os.File, error) {
	tmp := path + ".tmp"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", nil, err
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	return tmp, f, err
}

// writeResetAnswerFile writes the answer file with a new password for the setup account. Windows asks for an account in setup
// unless the answer file has one, so the password is stored there, where only SYSTEM and Administrators can read it. Each
// fleetd start writes a new one: Windows keeps the copy of the answer file a reset used where every user can read it. fleetd
// changes the account's password as soon as it starts after the reset, and deletes the account once Windows setup ended.
func writeResetAnswerFile(dir string, sys ResetSystem) error {
	password, err := newRandomPassword()
	if err != nil {
		return err
	}
	answerFile, err := resetAnswerFile(runtime.GOARCH, password)
	if err != nil {
		return err
	}
	return writeIfChanged(filepath.Join(dir, resetAnswerName), answerFile, sys)
}

// disarmReset removes fleetd's files, the answer file first, and the service a reset created to install fleetd: it would run the
// removed installer at every boot. An answer file IT put there stays; only fleetd's own runs fleetd's other files.
func disarmReset(dir string, sys ResetSystem) error {
	answer := filepath.Join(dir, resetAnswerName)
	existing, err := os.ReadFile(answer)
	fleetdFiles := false
	switch {
	case err == nil && !bytes.Contains(existing, []byte(resetMarker)):
		// IT's answer file stays.
	case err == nil:
		if err := os.Remove(answer); err != nil {
			return fmt.Errorf("remove the reset answer file: %w", err)
		}
		fleetdFiles = true
	case !errors.Is(err, fs.ErrNotExist):
		// Keep the MSI while an answer file may still be there.
		return fmt.Errorf("read the reset answer file: %w", err)
	}
	names := []string{resetScriptName, resetInstallerName, resetMSIName, resetAnswerName + ".tmp", resetScriptName + ".tmp",
		resetInstallerName + ".tmp", resetMSIName + ".tmp"}
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
			fleetdFiles = true
		}
	}
	// Only where fleetd's files were: a regular fleetd runs this at every start. The service goes first: the files it runs stay
	// until it's gone, so the next start tries again.
	if fleetdFiles {
		if err := sys.RemoveResetInstaller(); err != nil {
			return fmt.Errorf("remove the reset installer service: %w", err)
		}
	}
	var errs []error
	for _, name := range names {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// copyIfChanged copies src to dst unless dst has src's size and modification time and a trusted owner.
func copyIfChanged(src, dst string, sys ResetSystem) error {
	si, err := os.Stat(src)
	if err != nil {
		return err
	}
	if si.Size() == 0 {
		return fmt.Errorf("%s is empty", src)
	}
	if di, err := os.Stat(dst); err == nil && di.Size() == si.Size() && di.ModTime().Equal(si.ModTime()) && trustedFile(dst, sys) {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, out, err := createTemp(dst)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, in)
	if err == nil && n != si.Size() {
		err = fmt.Errorf("copied %d of %d bytes of %s", n, si.Size(), src)
	}
	if err == nil {
		// The rename is journaled and the data isn't: after a power cut, the MSI's name must not hold zeros.
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chtimes(tmp, si.ModTime(), si.ModTime())
	}
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// writeIfChanged replaces path with data, unless it already holds it and has a trusted owner.
func writeIfChanged(path string, data []byte, sys ResetSystem) error {
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) && trustedFile(path, sys) {
		return nil
	}
	tmp, f, err := createTemp(path)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

var (
	resetPasswordCharacters = regexp.MustCompile(`^[A-Za-z0-9_!-]+$`)
)

// newRandomPassword returns a random password that meets Windows' complexity rules whatever the random part holds.
func newRandomPassword() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b) + "aA1!", nil
}

// resetAnswerFile returns the answer file for a device of this architecture. It's fixed, apart from the password: the guide's
// answer file without IT's changes, plus specialize commands that make an encrypted C: boot after a reset and install fleetd.
func resetAnswerFile(arch, password string) ([]byte, error) {
	if arch != "amd64" && arch != "arm64" {
		return nil, fmt.Errorf("no answer file for architecture %q", arch)
	}
	if !resetPasswordCharacters.MatchString(password) {
		return nil, errors.New("the setup account's password may hold only letters, digits, -, _ and !")
	}
	return []byte(strings.NewReplacer("{{arch}}", arch, "{{password}}", password).Replace(resetAnswerFileTemplate)), nil
}

const resetAnswerFileTemplate = `<?xml version="1.0" encoding="utf-8"?>
` + resetMarker + `
<unattend xmlns="urn:schemas-microsoft-com:unattend" xmlns:wcm="http://schemas.microsoft.com/WMIConfig/2002/State">
  <settings pass="specialize">
    <component name="Microsoft-Windows-Deployment" processorArchitecture="{{arch}}" publicKeyToken="31bf3856ad364e35" language="neutral" versionScope="nonSxS">
      <RunSynchronous>
        <RunSynchronousCommand wcm:action="add">
          <Order>1</Order>
          <Path>cmd /c bcdedit /set {current} device partition=C: &gt;&gt; C:\Windows\Temp\zt-bcd.log 2&gt;&amp;1</Path>
        </RunSynchronousCommand>
        <RunSynchronousCommand wcm:action="add">
          <Order>2</Order>
          <Path>cmd /c bcdedit /set {current} osdevice partition=C: &gt;&gt; C:\Windows\Temp\zt-bcd.log 2&gt;&amp;1</Path>
        </RunSynchronousCommand>
        <RunSynchronousCommand wcm:action="add">
          <Order>3</Order>
          <Path>cmd /c for /f "tokens=2" %i in ('bcdedit /enum {current} ^| find "resumeobject"') do bcdedit /set %i device partition=C: &gt;&gt; C:\Windows\Temp\zt-bcd.log 2&gt;&amp;1</Path>
        </RunSynchronousCommand>
        <RunSynchronousCommand wcm:action="add">
          <Order>4</Order>
          <Path>cmd /c powershell -NoProfile -ExecutionPolicy Bypass -File C:\Recovery\AutoApply\zt-reset.ps1 &gt;&gt; C:\Windows\Temp\zt-reset.log 2&gt;&amp;1</Path>
        </RunSynchronousCommand>
      </RunSynchronous>
    </component>
  </settings>
  <settings pass="oobeSystem">
    <component name="Microsoft-Windows-Shell-Setup" processorArchitecture="{{arch}}" publicKeyToken="31bf3856ad364e35" language="neutral" versionScope="nonSxS">
      <OOBE>
        <HideEULAPage>true</HideEULAPage>
        <HideOEMRegistrationScreen>true</HideOEMRegistrationScreen>
        <HideOnlineAccountScreens>true</HideOnlineAccountScreens>
        <HideLocalAccountScreen>true</HideLocalAccountScreen>
        <ProtectYourPC>3</ProtectYourPC>
      </OOBE>
      <UserAccounts>
        <LocalAccounts>
          <LocalAccount wcm:action="add"><Name>` + SetupAccountName + `</Name><Description>` + SetupAccountDescription + `</Description><Group>Administrators</Group><Password><Value>{{password}}</Value><PlainText>true</PlainText></Password></LocalAccount>
        </LocalAccounts>
      </UserAccounts>
    </component>
  </settings>
</unattend>
`

// resetScript runs in specialize and makes the next boot install fleetd. Only "sc create" has worked there: the Task Scheduler
// service doesn't start in time. The service isn't a real one, so SCM reports a failed start, but it has started the installer every
// time.
//
// Windows is new after a reset and opens its setup pages before the MSI runs, so the MSI's Shift+F10 file is also written here.
const resetScript = `$ErrorActionPreference = 'Continue'
"$((Get-Date).ToUniversalTime().ToString('o')) zt-reset"
$tag = Join-Path $env:windir '` + disableCmdRequestTag + `'
New-Item -ItemType File -Force -Path $tag | Out-Null
"$tag $(Test-Path -LiteralPath $tag -PathType Leaf)"
$out = sc.exe create ` + constant.WindowsZeroTouchResetService + ` binPath= "cmd /c start powershell.exe -NoProfile -ExecutionPolicy Bypass -File ` + resetDir + `\` + resetInstallerName + `" start= auto obj= LocalSystem 2>&1
"sc create exit $LASTEXITCODE $out"
`

// resetInstaller runs at each full boot after a reset (a Fast Startup power-on skips it), as SYSTEM, until it installs fleetd from
// the MSI fleetd kept. An install after Windows setup ended still runs zero-touch (see ResetPending).
const resetInstaller = `$log = 'C:\Windows\Temp\zt-install.log'
function L($m) { ((Get-Date).ToUniversalTime().ToString('o') + ' ' + $m) | Add-Content $log }
# Windows is new after a reset, and so is this log: without it, this is the first boot after the reset, before anyone can sign in.
$first = -not (Test-Path -LiteralPath $log)
# Windows keeps a copy of the answer file in its reset log. Only that copy goes, at that first boot, before the install. It's
# done before the first log line, so a run that stops halfway leaves the next boot as the first.
$copy = 'C:\Windows\Logs\PBR\Panther\Unattend.xml'
$fleetdText = '` + resetMarker + `', '` + SetupAccountDescription + `'
$cleanup = 'not the first run'
if ($first) {
  try {
    if (-not (Test-Path -LiteralPath $copy -PathType Leaf)) {
      $cleanup = 'not found'
    } else {
      $links = @('C:\Windows\Logs\PBR', 'C:\Windows\Logs\PBR\Panther', $copy) |
        Where-Object { (Get-Item -LiteralPath $_ -Force -ErrorAction Stop).Attributes -band [IO.FileAttributes]::ReparsePoint }
      if ($links) {
        $cleanup = "kept, $($links -join ', ') is a link"
      } elseif (Select-String -LiteralPath $copy -SimpleMatch -CaseSensitive -Quiet -ErrorAction Stop -Pattern $fleetdText) {
        Remove-Item -LiteralPath $copy -Force -ErrorAction Stop
        $cleanup = 'removed'
      } else {
        $cleanup = 'kept, not from fleetd'
      }
    }
  } catch { $cleanup = "failed: $_" }
}
L "start, first run: $first"
L "${copy}: $cleanup"
$code = -1
for ($i = 1; $i -le 10; $i++) {
  try {
    # -Wait would also wait for any process msiexec leaves running. Without -Wait the process object may hold no handle yet, and
    # ExitCode can't be read if msiexec exits before one is opened.
    $p = Start-Process msiexec.exe -ArgumentList '/i', '` + resetDir + `\` + resetMSIName + `', '/qn', '/norestart', '/l*v!', 'C:\Windows\Temp\zt-msi.log' -PassThru
    $null = $p.Handle
    $p.WaitForExit()
    $code = $p.ExitCode
  } catch { L "msiexec error $_" }
  L "msiexec exit $code"
  # 1618: another install is running, for example the package Fleet's Reset reapplies.
  if ($code -ne 1618) { break }
  Start-Sleep 30
}
# 1638: another version of fleetd is installed already. With another code but fleetd's service there, the package Fleet's Reset
# reapplies installed fleetd first, and msiexec failed to repair it.
$installed = $code -eq 0 -or $code -eq 3010 -or $code -eq 1638
if (-not $installed -and $code -ne 1618 -and (Get-Service -Name '` + constant.SystemServiceName + `' -ErrorAction SilentlyContinue)) {
  $installed = $true
  L 'fleetd was already installed'
}
if ($installed) {
  sc.exe delete ` + constant.WindowsZeroTouchResetService + ` 2>&1 | Out-Null
  L 'installed'
} else {
  L 'will retry at the next boot'
}
`
