# Learn more about install scripts:
# http://fleetdm.com/learn-more-about/install-scripts
#
# Each NetLogo release has its own UpgradeCode and installs side by side, so after
# installing, this removes older NetLogo releases. Newer ones are left in place.

$logFile = "${env:TEMP}/fleet-install-software.log"

# 3010 = reboot required, 1641 = reboot initiated, 1605 = already uninstalled
$successCodes = @(0, 3010, 1641)
$uninstallSuccessCodes = @(0, 3010, 1641, 1605)

function Get-MsiProperty($path, $name) {
  $installer = New-Object -ComObject WindowsInstaller.Installer
  $db = $installer.GetType().InvokeMember('OpenDatabase', 'InvokeMethod', $null, $installer, @($path, 0))
  $view = $db.GetType().InvokeMember('OpenView', 'InvokeMethod', $null, $db, @("SELECT Value FROM Property WHERE Property = '$name'"))
  $view.GetType().InvokeMember('Execute', 'InvokeMethod', $null, $view, $null) | Out-Null
  $record = $view.GetType().InvokeMember('Fetch', 'InvokeMethod', $null, $view, $null)
  $value = $record.GetType().InvokeMember('StringData', 'GetProperty', $null, $record, @(1))
  $view.GetType().InvokeMember('Close', 'InvokeMethod', $null, $view, $null) | Out-Null
  # Release the database so msiexec can open the package.
  foreach ($o in @($record, $view, $db, $installer)) { [void][Runtime.InteropServices.Marshal]::ReleaseComObject($o) }
  return $value
}

try {

$newVersion = [version](Get-MsiProperty $env:INSTALLER_PATH 'ProductVersion')

$installProcess = Start-Process msiexec.exe `
  -ArgumentList "/quiet /norestart /lv `"${logFile}`" /i `"${env:INSTALLER_PATH}`"" `
  -PassThru -Verb RunAs -Wait -ErrorAction Stop

Get-Content $logFile -Tail 500

if ($successCodes -notcontains $installProcess.ExitCode) {
  Exit $installProcess.ExitCode
}

$uninstallRoots = @(
  'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*',
  'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'
)
$older = @(Get-ItemProperty -Path $uninstallRoots -ErrorAction SilentlyContinue | Where-Object {
  $_.DisplayName -like 'NetLogo *' -and $_.Publisher -eq 'CCL' -and
  $_.PSChildName -match '^\{[0-9A-Fa-f-]+\}$' -and
  ($_.DisplayVersion -as [version]) -and ([version]$_.DisplayVersion -lt $newVersion)
})

foreach ($entry in $older) {
  Write-Host "Removing older $($entry.DisplayName) ($($entry.PSChildName))"
  $process = Start-Process msiexec.exe -ArgumentList "/x $($entry.PSChildName) /qn /norestart" -PassThru -Wait
  Write-Host "Uninstall exit code: $($process.ExitCode)"
  if ($uninstallSuccessCodes -notcontains $process.ExitCode) {
    Exit $process.ExitCode
  }
}

Exit 0

} catch {
  Write-Host "Error: $_"
  Exit 1
}
