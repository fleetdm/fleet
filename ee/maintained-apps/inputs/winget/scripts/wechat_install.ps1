# Learn more about .exe install scripts:
# http://fleetdm.com/learn-more-about/exe-install-scripts

$exeFilePath = "${env:INSTALLER_PATH}"

$uninstallRoots = @(
  'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall',
  'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall'
)

function Stop-WeChat([string]$installDir) {
  $running = @(Get-Process -ErrorAction SilentlyContinue |
    Where-Object { $_.Path -and $_.Path.StartsWith("$installDir\", [System.StringComparison]::OrdinalIgnoreCase) })
  $running | Stop-Process -Force -ErrorAction SilentlyContinue
  $running | Wait-Process -Timeout 30 -ErrorAction SilentlyContinue
  if ($running | Where-Object { -not $_.HasExited }) { Throw "Couldn't close WeChat in $installDir." }
}

# The silent installer waits forever if WeChat 4 is open, so close it first.
function Stop-WeChat4 {
  foreach ($root in $uninstallRoots) {
    $key = Get-ItemProperty "$root\Weixin" -ErrorAction SilentlyContinue
    if ($key.UninstallString) { Stop-WeChat (Split-Path -Parent $key.UninstallString.Trim('"')) }
  }
}

# WeChat 4 installs next to WeChat 3 instead of replacing it, and both are listed
# as "WeChat". Remove WeChat 3 first: afterwards would also remove the Start menu
# shortcut they share. Chat history in the user's Documents folder isn't touched.
function Remove-WeChat3 {
  foreach ($root in $uninstallRoots) {
    $keyPath = "$root\WeChat"
    $key = Get-ItemProperty $keyPath -ErrorAction SilentlyContinue
    if (-not $key) { continue }

    $uninstallExe = "$($key.UninstallString)".Trim('"')
    if (-not $uninstallExe) { Throw "WeChat $($key.DisplayVersion) has no uninstall command." }
    $installDir = Split-Path -Parent $uninstallExe
    if (-not (Test-Path -LiteralPath $uninstallExe)) {
      if (Test-Path -LiteralPath "$installDir\WeChat.exe") {
        Throw "The uninstaller for WeChat $($key.DisplayVersion) is missing from $installDir."
      }
      Write-Host "WeChat $($key.DisplayVersion) was already deleted. Removing its leftover entry."
      Remove-Item $keyPath -Recurse -Force
      continue
    }

    # The uninstaller deletes this whole folder, so stop if chat history is stored in it.
    if (Test-Path -LiteralPath "$installDir\WeChat Files") {
      Throw "WeChat $($key.DisplayVersion) stores chat history in its install folder ($installDir). Move it before upgrading to WeChat 4."
    }

    Write-Host "Removing WeChat $($key.DisplayVersion) from $installDir"
    Stop-WeChat $installDir

    # _?= keeps the uninstaller from handing off to a copy of itself, so its exit code is real.
    $process = Start-Process -FilePath $uninstallExe -ArgumentList "/S _?=$installDir" -PassThru -NoNewWindow
    $null = $process.Handle  # keeps ExitCode readable after the process exits
    if (-not $process.WaitForExit(300000)) {
      Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
      Throw "Timed out removing WeChat $($key.DisplayVersion)."
    }
    Write-Host "Uninstall exit code: $($process.ExitCode)"
    if (Test-Path $keyPath) {
      Throw "WeChat $($key.DisplayVersion) is still installed."
    }
    Remove-Item -LiteralPath $installDir -Recurse -Force -ErrorAction SilentlyContinue
  }
}

try {

Remove-WeChat3
Stop-WeChat4

# NSIS installer: /S installs silently
$processOptions = @{
  FilePath     = "$exeFilePath"
  ArgumentList = @("/S")
  PassThru     = $true
  Wait         = $true
  NoNewWindow  = $true
}

$process = Start-Process @processOptions
$exitCode = $process.ExitCode

Write-Host "Install exit code: $exitCode"
Exit $exitCode

} catch {
  Write-Host "Error: $_"
  Exit 1
}
