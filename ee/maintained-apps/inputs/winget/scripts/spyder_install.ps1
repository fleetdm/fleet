# Learn more about .exe install scripts:
# http://fleetdm.com/learn-more-about/exe-install-scripts
#
# Spyder's installer refuses to install into a folder that isn't empty, so it can't
# update an existing copy. This script closes Spyder, moves the existing copy aside,
# and puts it back if the install fails.

$exeFilePath = "${env:INSTALLER_PATH}"

$installDir = "${env:ProgramData}\spyder-6"
$uninstallKey = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Spyder 6'

# Standard users can create folders in ProgramData but not in Program Files, so
# they can't plant files for this script to restore.
$previousDir = "${env:ProgramFiles}\spyder-6.previous"
$discardedDir = "${env:ProgramFiles}\spyder-6.discarded"

function Remove-Folder($path) {
  # rmdir is much faster than Remove-Item here, and \\?\ allows long paths.
  if (Test-Path $path) { & cmd.exe /c rmdir /s /q "\\?\$path" }
}

function Move-Folder($from, $to) {
  # Moving fails while a closing process still holds a file, so retry for a while.
  $stopwatch = [Diagnostics.Stopwatch]::StartNew()
  while ($true) {
    try { [IO.Directory]::Move($from, $to); return } catch {
      if ($stopwatch.Elapsed.TotalSeconds -ge 60) { throw }
      Start-Sleep -Seconds 2
    }
  }
}

function Restore-Previous {
  Remove-Folder $installDir
  Move-Folder $previousDir $installDir
}

try {

if (-not (Test-Path $exeFilePath)) {
  Write-Host "Error: Installer file not found at: $exeFilePath"
  Exit 1
}

# Finish what an interrupted run left behind.
Remove-Folder $discardedDir
if (Test-Path $previousDir) { Restore-Previous }

$previous = Get-ItemProperty -Path $uninstallKey -ErrorAction SilentlyContinue |
  Where-Object { $_.UninstallString -like "*$installDir\*" }

if ($previous -and (Test-Path $installDir)) {
  Get-Process -ErrorAction SilentlyContinue |
    Where-Object { $_.Path -and $_.Path -like "$installDir\*" } |
    Stop-Process -Force -ErrorAction SilentlyContinue

  Write-Host "Moving Spyder $($previous.DisplayVersion) aside."
  Move-Folder $installDir $previousDir
}

try {
  $process = Start-Process -FilePath $exeFilePath -ArgumentList "/S" -PassThru -Wait
  $exitCode = $process.ExitCode
  Write-Host "Install exit code: $exitCode"
} catch {
  Write-Host "Error: $_"
  $exitCode = 1
}

if (Test-Path $previousDir) {
  if ($exitCode -eq 0) {
    Move-Folder $previousDir $discardedDir
    Remove-Folder $discardedDir
  } else {
    Write-Host "Restoring Spyder $($previous.DisplayVersion)."
    Restore-Previous
    Set-ItemProperty -Path $uninstallKey -Name DisplayVersion -Value $previous.DisplayVersion
  }
}

Exit $exitCode

} catch {
  Write-Host "Error: $_"
  Exit 1
}
