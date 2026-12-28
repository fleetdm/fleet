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
  if (-not $uninstallExe) {
    Write-Host "WeChat $($key.DisplayVersion) has no uninstall command."
    $exitCode = 1
    continue
  }
  $installDir = Split-Path -Parent $uninstallExe
  if (-not (Test-Path -LiteralPath $uninstallExe)) {
    if ((Test-Path -LiteralPath "$installDir\Weixin.exe") -or (Test-Path -LiteralPath "$installDir\WeChat.exe")) {
      Write-Host "The uninstaller for WeChat $($key.DisplayVersion) is missing from $installDir."
      $exitCode = 1
      continue
    }
    Write-Host "WeChat $($key.DisplayVersion) was already deleted. Removing its leftover entry."
    Remove-Item $keyPath -Recurse -Force
    continue
  }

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
  if ($process.ExitCode -notin @(0, 3010, 1641)) { $exitCode = $process.ExitCode }
  if (Test-Path $keyPath) {
    Write-Host "WeChat $($key.DisplayVersion) is still installed."
    if ($exitCode -eq 0) { $exitCode = 1 }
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
