# Learn more about .msi install scripts:
# http://fleetdm.com/learn-more-about/msi-install-scripts
#
# Clockify's MSI installs per user by default, so under Fleet's SYSTEM context it
# would land in the SYSTEM account's profile, where no one can open it. This
# script forces an install into Program Files for all users. It first closes
# Clockify and removes any copy registered only to the SYSTEM account, because
# the MSI can't upgrade that copy to an all-users install.

$logFile = "${env:TEMP}/fleet-install-software.log"
$msiFilePath = "${env:INSTALLER_PATH}"
$installDir = Join-Path $env:ProgramFiles "Clockify"
$exePath = Join-Path $installDir "ClockifyWindows.exe"
$upgradeCode = '{A17CEE88-470D-49D0-A58D-40D503A0BEBF}'
$timeoutSeconds = 600

# Runs msiexec, returning its exit code. Reboot-required codes count as success.
function Invoke-Msiexec([string]$arguments) {
  $process = Start-Process msiexec.exe -ArgumentList $arguments -PassThru
  # Reading Handle now keeps ExitCode available after WaitForExit(timeout).
  $null = $process.Handle
  if (-not $process.WaitForExit($timeoutSeconds * 1000)) {
    Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
    Write-Host "Timed out after $timeoutSeconds seconds waiting for msiexec."
    return 1460  # ERROR_TIMEOUT
  }
  Write-Host "msiexec exit code: $($process.ExitCode)"
  if ($process.ExitCode -eq 3010 -or $process.ExitCode -eq 1641) { return 0 }
  return $process.ExitCode
}

try {

$installer = New-Object -ComObject "WindowsInstaller.Installer"
foreach ($productCode in @($installer.RelatedProducts($upgradeCode))) {
  # 0 = installed for this account only; 1 = installed machine-wide
  if ($installer.ProductInfo($productCode, "AssignmentType") -ne "0") { continue }

  Get-Process -ErrorAction SilentlyContinue |
    Where-Object { $_.Path -and $_.Path.StartsWith("$installDir\", [System.StringComparison]::OrdinalIgnoreCase) } |
    Stop-Process -Force -ErrorAction SilentlyContinue

  Write-Host "Removing the copy of Clockify registered to the SYSTEM account ($productCode)"
  $exitCode = Invoke-Msiexec "/x $productCode /quiet /norestart"
  if ($exitCode -ne 0) { Exit $exitCode }
}

# PREVIOUSINSTALLDIR keeps the MSI from opening Clockify as SYSTEM after an upgrade.
$exitCode = Invoke-Msiexec ("/i `"$msiFilePath`" /quiet /norestart /lv `"$logFile`" " +
  "ALLUSERS=1 INSTALLFOLDER=`"$installDir`" PREVIOUSINSTALLDIR=`"$installDir`" INSTALLDESKTOPSHORTCUT=0")
if ($exitCode -ne 0) {
  Get-Content $logFile -Tail 500
  Exit $exitCode
}

if (-not (Test-Path -LiteralPath $exePath)) {
  Throw "Clockify installed, but $exePath was not found."
}

# Earlier Clockify versions left shortcuts in the Default user profile, which
# new accounts would inherit.
$shell = New-Object -ComObject WScript.Shell
$defaultProfile = (Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList').Default
foreach ($stray in @(
  (Join-Path $defaultProfile "AppData\Roaming\Microsoft\Windows\Start Menu\Programs\Clockify.lnk"),
  (Join-Path $defaultProfile "Desktop\Clockify.lnk")
)) {
  if ((Test-Path -LiteralPath $stray) -and $shell.CreateShortcut($stray).TargetPath -eq $exePath) {
    Remove-Item -LiteralPath $stray -Force -ErrorAction SilentlyContinue
  }
}

Exit 0

} catch {
  Write-Host "Error: $_"
  Exit 1
}
