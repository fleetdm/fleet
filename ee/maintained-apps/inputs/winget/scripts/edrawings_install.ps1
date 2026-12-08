# Learn more about .exe install scripts:
# http://fleetdm.com/learn-more-about/exe-install-scripts
#
# eDrawings ships as an InstallShield setup.exe wrapping an MSI. Each yearly
# release (2026, 2027, ...) installs side by side with the previous one, so
# after a successful install this removes older releases. Otherwise an older
# release keeps the patch policy failing.

$exeFilePath = "${env:INSTALLER_PATH}"
$upgradeCode = '{AE90904E-505B-47D0-A91B-13A55A4E2996}'
$timeoutSeconds = 600
$successCodes = @(0, 3010, 1641)

# [version] sorts 35.0.5100 below 35.0.5100.0, so compare four-part versions.
function ConvertTo-FullVersion($text) {
  $v = $null
  if (-not [version]::TryParse("$text", [ref]$v)) { return $null }
  [version]::new($v.Major, $v.Minor, [Math]::Max($v.Build, 0), [Math]::Max($v.Revision, 0))
}

function Get-EDrawingsProducts {
  $installer = New-Object -ComObject "WindowsInstaller.Installer"
  foreach ($productCode in $installer.RelatedProducts($upgradeCode)) {
    [pscustomobject]@{
      ProductCode = $productCode
      Name        = $installer.ProductInfo($productCode, "ProductName")
      Version     = ConvertTo-FullVersion $installer.ProductInfo($productCode, "VersionString")
    }
  }
}

try {

$targetVersion = ConvertTo-FullVersion (Get-Item -LiteralPath $exeFilePath).VersionInfo.FileVersion
if (-not $targetVersion) {
  Write-Host "Could not read the installer version"
  Exit 1
}
Write-Host "Installer version: $targetVersion"

$process = Start-Process -FilePath "$exeFilePath" `
  -ArgumentList "/S /V/quiet /V/norestart" -PassThru
if (-not $process.WaitForExit($timeoutSeconds * 1000)) {
  Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
  Write-Host "Install timed out after $timeoutSeconds seconds"
  Exit 1603
}
$exitCode = $process.ExitCode
Write-Host "Install exit code: $exitCode"

if ($successCodes -notcontains $exitCode) {
  Exit $exitCode
}

# Confirm the new release registered before removing older ones.
$installed = @(Get-EDrawingsProducts | Where-Object { $_.Version -and $_.Version -ge $targetVersion })
if ($installed.Count -eq 0) {
  Write-Host "eDrawings $targetVersion is not registered after install"
  Exit 1603
}

$older = @(Get-EDrawingsProducts | Where-Object { $_.Version -and $_.Version -lt $targetVersion })
if ($older.Count -gt 0) {
  Get-Process -Name "eDrawings*" -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
}

foreach ($product in $older) {
  Write-Host "Removing older release: $($product.Name) $($product.Version)"
  $p = Start-Process msiexec.exe -ArgumentList @("/quiet", "/x", $product.ProductCode, "/norestart") -PassThru
  if (-not $p.WaitForExit($timeoutSeconds * 1000)) {
    Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue
    Write-Host "Uninstall of $($product.ProductCode) timed out"
    Exit 1603
  }
  Write-Host "Uninstall exit code: $($p.ExitCode)"
  if ($successCodes -notcontains $p.ExitCode) {
    Exit $p.ExitCode
  }
}

Exit 0

} catch {
  Write-Host "Error: $_"
  Exit 1
}
