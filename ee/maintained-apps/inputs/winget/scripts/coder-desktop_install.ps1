# Learn more about .exe install scripts:
# http://fleetdm.com/learn-more-about/exe-install-scripts
#
# Coder Desktop ships as a per-machine WiX Burn bundle that needs the .NET
# Desktop Runtime. When the runtime is missing, the bundle runs Microsoft's
# runtime installer without /quiet, which waits forever on a hidden window under
# SYSTEM. So fetch the bundle's runtime installer with /layout and install it
# silently first, but only if no runtime of that major version is installed.

$exeFilePath = "${env:INSTALLER_PATH}"
$successCodes = @(0, 3010, 1641)
$layoutDir = Join-Path $env:TEMP "coder-desktop-layout-$([guid]::NewGuid())"

try {

$p = Start-Process -FilePath $exeFilePath `
  -ArgumentList '/layout', "`"$layoutDir`"", '/quiet', '/norestart' `
  -PassThru -Wait
if ($p.ExitCode -ne 0) {
  Write-Host "Couldn't download the bundle's prerequisites (exit code $($p.ExitCode))."
  Exit $p.ExitCode
}

$osArch = (Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager\Environment').PROCESSOR_ARCHITECTURE

foreach ($runtime in @(Get-ChildItem -LiteralPath $layoutDir -Filter '*Runtime*.exe' -File)) {
  $product = $runtime.VersionInfo.ProductName
  if ($product -match 'Desktop Runtime (?:- )?(\d+)\.\S+ \((\w+)\)') {
    $major = $Matches[1]
    # x64 runtimes on Windows on Arm live under dotnet\x64.
    $dotnetRoot = if ($Matches[2] -eq 'x64' -and $osArch -eq 'ARM64') {
      "${env:ProgramW6432}\dotnet\x64"
    } else {
      "${env:ProgramW6432}\dotnet"
    }
    if (Get-ChildItem "$dotnetRoot\shared\Microsoft.WindowsDesktop.App" -Directory -Filter "$major.*" -ErrorAction SilentlyContinue) {
      Write-Host "$product isn't needed: a $major.x runtime is already installed."
      continue
    }
  }

  Write-Host "Installing $product..."
  $p = Start-Process -FilePath $runtime.FullName `
    -ArgumentList '/install', '/quiet', '/norestart' `
    -PassThru -Wait
  Write-Host "Runtime install exit code: $($p.ExitCode)"
  if ($successCodes -notcontains $p.ExitCode) { Exit $p.ExitCode }
}

# Fleet runs as SYSTEM and can't ask the app to close, so stop it and the
# Mutagen file sync it starts. Otherwise they keep their files locked. The MSI
# stops the VPN service itself.
$running = @(Get-Process -ErrorAction SilentlyContinue | Where-Object {
  $_.Path -like '*\Coder Desktop\app\*' -or $_.Path -like '*\Coder Desktop\vpn\*'
})
foreach ($proc in $running) {
  Write-Host "Stopping $($proc.Name) (PID $($proc.Id))."
  Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
}
$running | Wait-Process -Timeout 30 -ErrorAction SilentlyContinue

$p = Start-Process -FilePath $exeFilePath `
  -ArgumentList '/quiet', '/norestart' `
  -PassThru -Wait
$exitCode = $p.ExitCode
Write-Host "Install exit code: $exitCode"
if ($successCodes -contains $exitCode) { Exit 0 }
Exit $exitCode

} catch {
  Write-Host "Error: $_"
  Exit 1
} finally {
  Remove-Item -LiteralPath $layoutDir -Recurse -Force -ErrorAction SilentlyContinue
}
