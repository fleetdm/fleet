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

# The installer overwrites DisplayVersion but not this value, so an interrupted
# run can still tell which version it moved aside.
$savedVersionName = 'FleetPreviousVersion'

# 3010 = reboot required, 1641 = reboot initiated
$successCodes = @(0, 3010, 1641)

function Stop-Spyder {
  Get-Process -ErrorAction SilentlyContinue |
    Where-Object { $_.Path -and $_.Path -like "$installDir\*" } |
    Stop-Process -Force -ErrorAction SilentlyContinue
}

function Remove-Folder($path) {
  # Deleting fails while a closing process still holds a file, so retry for a while.
  $stopwatch = [Diagnostics.Stopwatch]::StartNew()
  while (Test-Path $path) {
    # rmdir is much faster than Remove-Item here, and \\?\ allows long paths.
    & cmd.exe /c rmdir /s /q "\\?\$path"
    if (-not (Test-Path $path)) { return }
    if ($stopwatch.Elapsed.TotalSeconds -ge 60) { throw "Could not remove $path" }
    Start-Sleep -Seconds 2
  }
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

function Get-SavedVersion {
  (Get-ItemProperty -Path $uninstallKey -ErrorAction SilentlyContinue).$savedVersionName
}

function Restore-Previous {
  Stop-Spyder
  Remove-Folder $installDir

  # Set the version before moving, so stopping in between leaves a copy to restore.
  Set-ItemProperty -Path $uninstallKey -Name DisplayVersion -Value (Get-SavedVersion) -ErrorAction Stop
  Move-Folder $previousDir $installDir
}

try {

if (-not (Test-Path $exeFilePath)) {
  Write-Host "Error: Installer file not found at: $exeFilePath"
  Exit 1
}

# Finish what an interrupted run left behind.
Remove-Folder $discardedDir
if (Test-Path $previousDir) {
  # Without a saved version, Spyder was uninstalled after the interrupted run.
  if (Get-SavedVersion) { Restore-Previous } else { Remove-Folder $previousDir }
}

$previous = Get-ItemProperty -Path $uninstallKey -ErrorAction SilentlyContinue |
  Where-Object { $_.UninstallString -like "*$installDir\*" }

if ($previous -and (Test-Path $installDir)) {
  Stop-Spyder

  Write-Host "Moving Spyder $($previous.DisplayVersion) aside."
  Set-ItemProperty -Path $uninstallKey -Name $savedVersionName -Value $previous.DisplayVersion -ErrorAction Stop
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

$succeeded = $successCodes -contains $exitCode

if (Test-Path $previousDir) {
  if ($succeeded) {
    # The new version is installed, so a failed cleanup is left for the next run.
    try {
      Move-Folder $previousDir $discardedDir
      Remove-Folder $discardedDir
    } catch {
      Write-Host "Could not remove the previous version: $_"
    }
  } else {
    Write-Host "Restoring Spyder $($previous.DisplayVersion)."
    Restore-Previous
  }
  Remove-ItemProperty -Path $uninstallKey -Name $savedVersionName -ErrorAction SilentlyContinue
}

if ($succeeded) { Exit 0 }
Exit $exitCode

} catch {
  Write-Host "Error: $_"
  Exit 1
}
