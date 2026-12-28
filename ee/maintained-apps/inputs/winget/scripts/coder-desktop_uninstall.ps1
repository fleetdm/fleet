# Coder Desktop is a per-machine WiX Burn bundle. Run the bundle's cached copy
# recorded in its ARP entry (BundleCachePath) with /uninstall. The inner MSI's
# hidden ARP entry, "Coder Desktop (Core)", is removed along with it.

$arpPaths = @(
  'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall',
  'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall'
)

try {

$bundles = @(foreach ($arpPath in $arpPaths) {
  Get-ItemProperty "$arpPath\*" -ErrorAction SilentlyContinue | Where-Object {
    $_.DisplayName -eq 'Coder Desktop' -and $_.BundleCachePath
  }
})

if ($bundles.Count -eq 0) {
  Write-Host "Coder Desktop bundle not found in the uninstall registry."
  Exit 1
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

$exitCode = 0
foreach ($bundle in $bundles) {
  $bundlePath = $bundle.BundleCachePath
  if (-not (Test-Path -LiteralPath $bundlePath)) {
    Write-Host "Cached bundle not found: $bundlePath"
    $exitCode = 1
    continue
  }
  Write-Host "Uninstalling: $bundlePath"
  $p = Start-Process -FilePath $bundlePath `
    -ArgumentList '/uninstall', '/quiet', '/norestart' `
    -PassThru -Wait
  Write-Host "Uninstall exit code: $($p.ExitCode)"
  if ($p.ExitCode -notin 0, 3010, 1641) { $exitCode = $p.ExitCode }
}

# The VPN service writes logs to the install folder, which the MSI leaves behind.
$installDir = "${env:ProgramW6432}\Coder Desktop"
if ($exitCode -eq 0 -and (Test-Path -LiteralPath $installDir)) {
  Remove-Item -Path "$installDir\coder-desktop-service*.log" -Force -ErrorAction SilentlyContinue
  if (-not (Get-ChildItem -LiteralPath $installDir -Force -ErrorAction SilentlyContinue)) {
    Remove-Item -LiteralPath $installDir -Force -ErrorAction SilentlyContinue
  }
}

Exit $exitCode

} catch {
  Write-Host "Error: $_"
  Exit 1
}
