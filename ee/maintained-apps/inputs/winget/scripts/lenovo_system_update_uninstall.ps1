# Fleet substitutes the winget ProductCode, which for this Inno installer is the
# uninstall registry key name rather than a GUID.
$packageId = $PACKAGE_ID
$uninstallArgs = "/VERYSILENT /SUPPRESSMSGBOXES /NORESTART"

# The installer is x86, so on 64-bit Windows it registers under Wow6432Node.
$paths = @(
    "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\$packageId",
    "HKLM:\SOFTWARE\Wow6432Node\Microsoft\Windows\CurrentVersion\Uninstall\$packageId"
)
$pf32 = if (${env:ProgramFiles(x86)}) { ${env:ProgramFiles(x86)} } else { $env:ProgramFiles }
$installDirs = @(Join-Path $pf32 'Lenovo\System Update')
$exitCode = 0

function Test-UnderInstallDir {
    param([string]$Path)
    if (-not $Path) { return $false }
    $Path = $Path.TrimStart('"')
    foreach ($dir in $installDirs) {
        if ($Path.StartsWith($dir.TrimEnd('\') + '\', [StringComparison]::OrdinalIgnoreCase)) { return $true }
    }
    return $false
}

# The uninstaller stops SUService but leaves Tvsukernel.exe and UACSdk.exe
# running. Their locked files make every later install fail with exit code 5.
function Stop-SystemUpdate {
    Get-CimInstance Win32_Service -ErrorAction SilentlyContinue |
        Where-Object { Test-UnderInstallDir $_.PathName } |
        ForEach-Object {
            Write-Host "Stopping service $($_.Name)."
            Stop-Service -Name $_.Name -Force -ErrorAction SilentlyContinue
        }
    for ($i = 0; $i -lt 10; $i++) {
        $procs = @(Get-CimInstance Win32_Process -ErrorAction SilentlyContinue |
            Where-Object { Test-UnderInstallDir $_.ExecutablePath })
        if ($procs.Count -eq 0) { return }
        foreach ($p in $procs) {
            Write-Host "Stopping $($p.Name) (PID $($p.ProcessId))."
            Stop-Process -Id $p.ProcessId -Force -ErrorAction SilentlyContinue
        }
        Start-Sleep -Seconds 2
    }
}

try {
    $key = $paths |
        ForEach-Object { Get-ItemProperty -Path $_ -ErrorAction SilentlyContinue } |
        Select-Object -First 1

    if ($key -and $key.InstallLocation) { $installDirs += $key.InstallLocation.Trim('"') }

    Stop-SystemUpdate

    if ($key) {
        $uninstallCommand = if ($key.QuietUninstallString) { $key.QuietUninstallString } else { $key.UninstallString }
        if ($uninstallCommand -match '^\s*"([^"]+)"\s*(.*)$') {
            $uninstallCommand = $Matches[1]; if ($Matches[2]) { $uninstallArgs = "$($Matches[2]) $uninstallArgs".Trim() }
        } elseif ($uninstallCommand -match '(?i)^\s*(.+?\.exe)\s*(.*)$') {
            $uninstallCommand = $Matches[1]; if ($Matches[2]) { $uninstallArgs = "$($Matches[2]) $uninstallArgs".Trim() }
        } elseif ($uninstallCommand -match '^\s*(\S+)\s*(.*)$') {
            $uninstallCommand = $Matches[1]; if ($Matches[2]) { $uninstallArgs = "$($Matches[2]) $uninstallArgs".Trim() }
        }

        Write-Host "Uninstall command: $uninstallCommand"; Write-Host "Uninstall args: $uninstallArgs"
        $processOptions = @{ FilePath = $uninstallCommand; PassThru = $true; Wait = $true }
        if ($uninstallArgs -ne '') { $processOptions.ArgumentList = $uninstallArgs }
        $process = Start-Process @processOptions
        $exitCode = $process.ExitCode; Write-Host "Uninstall exit code: $exitCode"
    } else {
        Write-Host "Uninstall entry not found for '$packageId'."
    }

    if ($exitCode -eq 0) {
        Stop-SystemUpdate
        foreach ($dir in ($installDirs | Select-Object -Unique)) {
            # Only remove a folder that is clearly this app's own.
            if ((Split-Path $dir.TrimEnd('\') -Leaf) -ne 'System Update') { continue }
            if (Test-Path -LiteralPath $dir) {
                Write-Host "Removing leftover folder $dir."
                Remove-Item -LiteralPath $dir -Recurse -Force -ErrorAction SilentlyContinue
                if (Test-Path -LiteralPath $dir) { Write-Host "Could not fully remove $dir." }
            }
        }
    }
} catch { Write-Host "Error: $_"; Exit 1 }

Exit $exitCode
