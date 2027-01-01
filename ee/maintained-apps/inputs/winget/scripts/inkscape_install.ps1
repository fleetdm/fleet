# Learn more about .msi install scripts:
# http://fleetdm.com/learn-more-about/msi-install-scripts
#
# Inkscape's MSI refuses to install over an older version, even though it can
# replace one, unless INKSCAPE_BYPASS_MSI_LAUNCH_CONDITION is set. It can't
# replace a copy that came from Inkscape's .exe installer, so that copy is closed
# and uninstalled first.

$logFile = "${env:TEMP}/fleet-install-software.log"

# 3010 = reboot required, 1641 = reboot initiated
$successCodes = @(0, 3010, 1641)

# The MSI registers under its product code, the .exe installer under this name.
$exeInstallKeys = @(
  'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Inkscape',
  'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\Inkscape'
)

try {

if (-not (Test-Path $env:INSTALLER_PATH)) {
  Write-Host "Error: Installer file not found at: $env:INSTALLER_PATH"
  Exit 1
}

foreach ($key in $exeInstallKeys) {
  $entry = Get-ItemProperty -Path $key -ErrorAction SilentlyContinue
  if (-not $entry -or $entry.UninstallString -notmatch '^\s*"?([^"]+\.exe)') { continue }
  $uninstaller = $Matches[1]

  if (Test-Path -LiteralPath $uninstaller) {
    $installDir = Split-Path -LiteralPath $uninstaller
    Get-Process -ErrorAction SilentlyContinue |
      Where-Object { $_.Path -and $_.Path.StartsWith("$installDir\", [StringComparison]::OrdinalIgnoreCase) } |
      Stop-Process -Force -ErrorAction SilentlyContinue

    # With _?= the uninstaller runs in place, so -Wait covers the whole removal.
    # It has to be last and unquoted.
    Write-Host "Removing Inkscape $($entry.DisplayVersion), installed from the .exe installer."
    $process = Start-Process $uninstaller -ArgumentList "/S _?=$installDir" -PassThru -Wait
    Write-Host "Uninstall exit code: $($process.ExitCode)"
    if ($successCodes -notcontains $process.ExitCode) { Exit $process.ExitCode }

    # An uninstaller that runs in place can't delete itself.
    Remove-Item -LiteralPath $uninstaller -Force -ErrorAction SilentlyContinue
  }

  if (Test-Path $key) { Remove-Item $key -Recurse -Force -ErrorAction Stop }
}

$installProcess = Start-Process msiexec.exe `
  -ArgumentList "/quiet /norestart /lv `"${logFile}`" /i `"${env:INSTALLER_PATH}`" INKSCAPE_BYPASS_MSI_LAUNCH_CONDITION=1" `
  -PassThru -Verb RunAs -Wait

Get-Content $logFile -Tail 500

if ($successCodes -contains $installProcess.ExitCode) {
  Exit 0
}

Exit $installProcess.ExitCode

} catch {
  Write-Host "Error: $_"
  Exit 1
}
