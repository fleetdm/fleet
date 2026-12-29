# Each NetLogo release has its own UpgradeCode and installs side by side, so this
# uninstalls every NetLogo release on the host.

# 3010 = reboot required, 1641 = reboot initiated, 1605 = already uninstalled
$successCodes = @(0, 3010, 1641, 1605)

try {

$uninstallRoots = @(
  'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*',
  'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'
)
$entries = @(Get-ItemProperty -Path $uninstallRoots -ErrorAction SilentlyContinue | Where-Object {
  $_.DisplayName -like 'NetLogo *' -and $_.Publisher -eq 'CCL' -and
  $_.PSChildName -match '^\{[0-9A-Fa-f-]+\}$'
})

if ($entries.Count -eq 0) {
  Write-Host "No NetLogo installation found; nothing to uninstall."
  Exit 0
}

$exitCode = 0
foreach ($entry in $entries) {
  Write-Host "Uninstalling $($entry.DisplayName) ($($entry.PSChildName))"
  $process = Start-Process msiexec.exe -ArgumentList "/x $($entry.PSChildName) /qn /norestart" -PassThru -Wait
  Write-Host "Uninstall exit code: $($process.ExitCode)"
  if ($successCodes -notcontains $process.ExitCode) {
    $exitCode = $process.ExitCode
  }
}

Exit $exitCode

} catch {
  Write-Host "Error: $_"
  Exit 1
}
