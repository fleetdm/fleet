# Removes every eDrawings release registered under its UpgradeCode. Yearly
# releases install side by side and share one UpgradeCode.

$upgradeCode = '{AE90904E-505B-47D0-A91B-13A55A4E2996}'
$timeoutSeconds = 600
$successCodes = @(0, 3010, 1641)

try {

Get-Process -Name "eDrawings*" -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue

$installer = New-Object -ComObject "WindowsInstaller.Installer"
foreach ($productCode in @($installer.RelatedProducts($upgradeCode))) {
  $process = Start-Process msiexec.exe -ArgumentList @("/quiet", "/x", $productCode, "/norestart") -PassThru
  if (-not $process.WaitForExit($timeoutSeconds * 1000)) {
    Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
    Write-Host "Uninstall of $productCode timed out"
    Exit 1603
  }
  Write-Host "Uninstall of $productCode exit code: $($process.ExitCode)"
  if ($successCodes -notcontains $process.ExitCode) {
    Exit $process.ExitCode
  }
}

Exit 0

} catch {
  Write-Host "Error: $_"
  Exit 1
}
