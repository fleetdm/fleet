# Learn more about .exe install scripts:
# http://fleetdm.com/learn-more-about/exe-install-scripts

$exeFilePath = "${env:INSTALLER_PATH}"
$displayNameLike = "Paseo [0-9]*"
$timeoutSeconds = 300

$uninstallRoots = @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall',
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall'
)

function Get-AppEntries {
    @(Get-ChildItem -Path $uninstallRoots -ErrorAction SilentlyContinue |
        ForEach-Object { Get-ItemProperty $_.PSPath -ErrorAction SilentlyContinue } |
        Where-Object { $_.DisplayName -like $displayNameLike })
}

try {

# Paseo's electron-builder installer defaults to a per-user install; /allusers
# makes it machine-wide.

# Setup can't replace Paseo while it's running and waits on a prompt nobody can
# answer, so stop it first. Unsaved changes are lost.
$installDirs = @(Get-AppEntries | ForEach-Object {
    if ($_.DisplayIcon) { Split-Path -Parent (($_.DisplayIcon -split ',')[0].Trim('"')) }
} | Where-Object { $_ } | Select-Object -Unique)
$getRunning = {
    @(Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Where-Object {
        $procPath = $_.ExecutablePath
        if (-not $procPath) { return $false }
        foreach ($dir in $installDirs) {
            if ($procPath.StartsWith("$dir\", [System.StringComparison]::OrdinalIgnoreCase)) { return $true }
        }
        return $false
    })
}
# @() again: the call unrolls the array, and in Windows PowerShell 5.1 a lone
# CimInstance has no Count.
$running = @(& $getRunning)
if ($running.Count) {
    Write-Host "Stopping Paseo ($($running.Count) processes) before installing."
    foreach ($proc in $running) {
        Stop-Process -Id $proc.ProcessId -Force -ErrorAction SilentlyContinue
    }
    $stopWatch = [Diagnostics.Stopwatch]::StartNew()
    while (($running = @(& $getRunning)).Count -and $stopWatch.Elapsed.TotalSeconds -lt 30) {
        Start-Sleep -Seconds 1
    }
    if ($running.Count) {
        $names = ($running | ForEach-Object { "$($_.Name) ($($_.ProcessId))" }) -join ', '
        Write-Host "Error: Paseo is still running ($names). Close it and try again."
        Exit 1
    }
}

$process = Start-Process -FilePath "$exeFilePath" -ArgumentList "/S /allusers" -PassThru
# Without a cached handle, ExitCode is empty once the process has exited.
$null = $process.Handle
if (-not $process.WaitForExit($timeoutSeconds * 1000)) {
    Write-Host "The installer didn't finish within $timeoutSeconds seconds."
    & taskkill.exe /PID $process.Id /T /F | Out-Null
    Exit 1
}
$exitCode = $process.ExitCode
Write-Host "Install exit code: $exitCode"
# 3010 and 1641 mean the install succeeded and needs a restart.
if ($exitCode -notin @(0, 1641, 3010)) {
    Exit $exitCode
}

# The installer can exit before its uninstall entry is written, and that entry is
# what Fleet's inventory reads.
$stopWatch = [Diagnostics.Stopwatch]::StartNew()
while (-not @(Get-AppEntries).Count -and $stopWatch.Elapsed.TotalSeconds -lt 60) {
    Start-Sleep -Seconds 2
}
if (-not @(Get-AppEntries).Count) {
    Write-Host "Error: the installer exited but Paseo isn't registered as installed."
    Exit 1
}

Exit 0

} catch {
  Write-Host "Error: $_"
  Exit 1
}
