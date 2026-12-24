# Uninstalls WeChat 4 (registered as "Weixin") and WeChat 3 (registered as "WeChat").
# Both can be installed at once. They're matched by registry key because the display
# name depends on the Windows language.
$keyPaths = @(
  'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Weixin',
  'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\Weixin',
  'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\WeChat',
  'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\WeChat'
)

$exitCode = 0
$found = $false

try {

foreach ($keyPath in $keyPaths) {
  $key = Get-ItemProperty $keyPath -ErrorAction SilentlyContinue
  if (-not $key) { continue }
  $found = $true

  $uninstallExe = "$($key.UninstallString)".Trim('"')
  if (-not $uninstallExe -or -not (Test-Path -LiteralPath $uninstallExe)) {
    Write-Host "WeChat $($key.DisplayVersion) is registered but its uninstaller is missing. Removing the entry."
    Remove-Item $keyPath -Recurse -Force
    continue
  }
  $installDir = Split-Path -Parent $uninstallExe

  Write-Host "Uninstalling WeChat $($key.DisplayVersion) from $installDir"
  Get-Process -ErrorAction SilentlyContinue |
    Where-Object { $_.Path -and $_.Path.StartsWith("$installDir\", [System.StringComparison]::OrdinalIgnoreCase) } |
    Stop-Process -Force -ErrorAction SilentlyContinue

  # _?= keeps the uninstaller from handing off to a copy of itself, so its exit code is real.
  $process = Start-Process -FilePath $uninstallExe -ArgumentList "/S _?=$installDir" -PassThru -NoNewWindow
  $null = $process.Handle  # keeps ExitCode readable after the process exits
  if (-not $process.WaitForExit(300000)) {
    Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
    Write-Host "Timed out uninstalling WeChat $($key.DisplayVersion)."
    $exitCode = 1
    continue
  }
  Write-Host "Uninstall exit code: $($process.ExitCode)"
  if (Test-Path $keyPath) {
    Write-Host "WeChat $($key.DisplayVersion) is still installed."
    $exitCode = if ($process.ExitCode -ne 0) { $process.ExitCode } else { 1 }
    continue
  }
  Remove-Item -LiteralPath $installDir -Recurse -Force -ErrorAction SilentlyContinue
}

if (-not $found) {
  Write-Host "Uninstall entry not found"
}

} catch {
  Write-Host "Error: $_"
  Exit 1
}

Exit $exitCode
