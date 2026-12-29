# Uninstalls Omnissa Horizon Client with its WiX Burn bundle's own quiet
# uninstall, which also removes the HTML5 Multimedia Redirection client and the
# Experience Management (telemetry) agent the bundle installed. Anything still
# registered afterwards (a bundle that couldn't run, or a partial bundle entry
# left by an interrupted install) is removed directly.

$displayName = 'Omnissa Horizon Client'
$packageCache = Join-Path $env:ProgramData 'Package Cache'
$bundleTimeoutSeconds = 900
$msiTimeoutSeconds = 300
$successCodes = @(0, 3010, 1641)

# Horizon Client, then Horizon HTML5 Multimedia Redirection Client.
$msiUpgradeCodes = @('{5BCBA8F7-2FC0-417E-9574-2C2AC26AB7CE}', '{00B3FB3C-D6B7-435C-AB07-D412C38A3CE5}')

$uninstallRoots = @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall',
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall'
)

function Get-BundleEntries {
    @(Get-ChildItem -Path $uninstallRoots -ErrorAction SilentlyContinue | Where-Object {
        $p = Get-ItemProperty $_.PSPath -ErrorAction SilentlyContinue
        $p.DisplayName -eq $displayName -and $p.WindowsInstaller -ne 1 -and (-not $p.Publisher -or $p.Publisher -like 'Omnissa*')
    })
}

function Get-InstalledMsiProducts($installer) {
    @($msiUpgradeCodes | ForEach-Object { $installer.RelatedProducts($_) })
}

try {

$installer = New-Object -ComObject 'WindowsInstaller.Installer'

# 1. The bundle's own uninstall. Its key name is the bundle id, which is also
#    its Package Cache folder; a partial entry has no BundleCachePath.
foreach ($key in Get-BundleEntries) {
    $props = Get-ItemProperty $key.PSPath
    $exe = $props.BundleCachePath
    if (-not $exe -or -not (Test-Path -LiteralPath $exe -PathType Leaf)) {
        $exe = Get-ChildItem -LiteralPath (Join-Path $packageCache $key.PSChildName) -Filter '*.exe' -File -ErrorAction SilentlyContinue |
            Select-Object -First 1 -ExpandProperty FullName
    }
    if (-not $exe -or -not $exe.StartsWith("$packageCache\", [StringComparison]::OrdinalIgnoreCase)) {
        Write-Host "No cached installer for bundle $($key.PSChildName)."
        continue
    }
    Write-Host "Running: `"$exe`" /uninstall /quiet /norestart"
    $process = Start-Process -FilePath $exe -ArgumentList '/uninstall /quiet /norestart' -PassThru
    if (-not $process.WaitForExit($bundleTimeoutSeconds * 1000)) {
        Write-Host "Bundle uninstall didn't finish in $($bundleTimeoutSeconds / 60) minutes; stopping it."
        & taskkill.exe /T /F /PID $process.Id 2>&1 | Out-Null
    } else {
        Write-Host "Bundle uninstall exit code: $($process.ExitCode)"
    }
}

# 2. Any Horizon MSI the bundle didn't remove.
foreach ($productCode in Get-InstalledMsiProducts $installer) {
    Write-Host "Running: msiexec /x $productCode /quiet /norestart"
    $process = Start-Process msiexec.exe -ArgumentList @('/x', $productCode, '/quiet', '/norestart') -PassThru
    if (-not $process.WaitForExit($msiTimeoutSeconds * 1000)) {
        Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
        Write-Host "msiexec didn't finish for $productCode."
        Exit 1603
    }
    Write-Host "msiexec exit code: $($process.ExitCode)"
    if ($successCodes -notcontains $process.ExitCode) { Exit $process.ExitCode }
}

$remaining = Get-InstalledMsiProducts $installer
if ($remaining.Count) {
    Write-Host "Error: still installed: $($remaining -join ', ')"
    Exit 1603
}

# 3. A bundle entry that's still registered with nothing left to uninstall.
foreach ($key in Get-BundleEntries) {
    Write-Host "Removing leftover bundle entry $($key.PSChildName)."
    Remove-Item -LiteralPath $key.PSPath -Recurse -Force
    $cacheDir = Join-Path $packageCache $key.PSChildName
    if (Test-Path -LiteralPath $cacheDir) { Remove-Item -LiteralPath $cacheDir -Recurse -Force -ErrorAction SilentlyContinue }
}

Exit 0

} catch {
    Write-Host "Error: $_"
    Exit 1
}
