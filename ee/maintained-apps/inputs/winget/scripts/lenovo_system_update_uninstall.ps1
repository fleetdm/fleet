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
            $name = $_.Name
            Write-Host "Stopping service $name."
            # Stop-Service can wait forever on a hung stop; the process kill below covers that.
            try {
                $svc = Get-Service -Name $name -ErrorAction Stop
                if ($svc.Status -ne 'Stopped') {
                    $svc.Stop()
                    $svc.WaitForStatus('Stopped', [TimeSpan]::FromSeconds(30))
                }
            } catch { Write-Host "Service $name did not stop cleanly: $($_.Exception.Message)" }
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

    if ($key -and $key.InstallLocation) {
        $registeredDir = $key.InstallLocation.Trim('"').TrimEnd('\')
        # Never widen the process match beyond this app's own folder.
        if ((Split-Path $registeredDir -Leaf) -eq 'System Update') { $installDirs += $registeredDir }
    }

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
        if ($exitCode -in @(3010, 1641)) { $exitCode = 0 }
    } else {
        Write-Host "Uninstall entry not found for '$packageId'."
    }

    if ($exitCode -eq 0) {
        Stop-SystemUpdate
        foreach ($dir in ($installDirs | Sort-Object -Unique)) {
            for ($i = 0; ($i -lt 5) -and (Test-Path -LiteralPath $dir); $i++) {
                if ($i -eq 0) { Write-Host "Removing leftover folder $dir." } else { Start-Sleep -Seconds 3 }
                Remove-Item -LiteralPath $dir -Recurse -Force -ErrorAction SilentlyContinue
            }
            # Files left here would block the next install, so report the uninstall as failed.
            if (Test-Path -LiteralPath $dir) { Write-Host "Could not fully remove $dir."; $exitCode = 1 }
        }
    }
} catch { Write-Host "Error: $_"; Exit 1 }

Exit $exitCode
