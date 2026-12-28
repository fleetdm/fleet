$softwareName = "Paseo"
# Versioned DisplayName ("Paseo 1.2.3").
$displayNameLike = "Paseo [0-9]*"
$timeoutSeconds = 300

$uninstallRoots = @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall',
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall'
)

function Get-AppEntries {
    # Fail closed: a registry error must not read as "not installed".
    @(Get-ChildItem -Path $uninstallRoots -ErrorAction Stop |
        ForEach-Object { Get-ItemProperty $_.PSPath -ErrorAction SilentlyContinue } |
        Where-Object { $_.DisplayName -like $displayNameLike })
}

$exitCode = 0

try {

$key = Get-AppEntries | Select-Object -First 1
if (-not $key) {
    Write-Host "Uninstaller for '$softwareName' not found."
    Exit 1
}

$uninstallCommand = if ($key.QuietUninstallString) { $key.QuietUninstallString } else { $key.UninstallString }
if ($uninstallCommand -match '^\s*"([^"]+)"\s*(.*)$') {
    $exePath = $matches[1]
    $uninstallArgs = $matches[2].Trim()
} elseif ($uninstallCommand -match '(?i)^\s*(.+?\.exe)\s*(.*)$') {
    $exePath = $matches[1]
    $uninstallArgs = $matches[2].Trim()
} else {
    Throw "Could not parse uninstall command: $uninstallCommand"
}
if ($uninstallArgs -notmatch '(?i)(^|\s)/S($|\s)') { $uninstallArgs = "$uninstallArgs /S".Trim() }
if ($uninstallArgs -notmatch '(?i)(^|\s)/allusers($|\s)') { $uninstallArgs = "$uninstallArgs /allusers".Trim() }

# The uninstaller can't remove files Paseo has open, so stop every process
# running from its install directory. Unsaved changes are lost.
$installDir = Split-Path -Parent $exePath
Get-CimInstance Win32_Process -ErrorAction SilentlyContinue |
    Where-Object { $_.ExecutablePath -and $_.ExecutablePath.StartsWith("$installDir\", [System.StringComparison]::OrdinalIgnoreCase) } |
    ForEach-Object {
        Write-Host "Stopping $($_.Name) (PID $($_.ProcessId))."
        Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue
    }

Write-Host "Uninstall command: $exePath"
Write-Host "Uninstall args: $uninstallArgs"
$process = Start-Process -FilePath $exePath -ArgumentList $uninstallArgs -PassThru
# Without a cached handle, ExitCode is empty once the process has exited.
$null = $process.Handle
if (-not $process.WaitForExit($timeoutSeconds * 1000)) {
    Write-Host "The uninstaller didn't finish within $timeoutSeconds seconds."
    & taskkill.exe /PID $process.Id /T /F | Out-Null
    Exit 1
}
$exitCode = $process.ExitCode
Write-Host "Uninstall exit code: $exitCode"
# 3010 and 1641 mean the uninstall succeeded and needs a restart.
if ($exitCode -in @(1641, 3010)) { $exitCode = 0 }

if ($exitCode -eq 0) {
    # The NSIS uninstaller relaunches itself from %TEMP% and exits before the
    # removal finishes, so wait for the uninstall entry to clear.
    $stopWatch = [Diagnostics.Stopwatch]::StartNew()
    do {
        Start-Sleep -Seconds 2
        $stillInstalled = $true
        try { $stillInstalled = [bool]@(Get-AppEntries).Count } catch { Write-Host "Could not query the uninstall registry: $_" }
    } while ($stillInstalled -and $stopWatch.Elapsed.TotalSeconds -lt $timeoutSeconds)

    if ($stillInstalled) {
        Write-Host "Could not confirm '$softwareName' was removed."
        $exitCode = 1
    } elseif (Test-Path -LiteralPath $installDir) {
        # The uninstaller deletes its entry even when a locked file kept it from
        # removing the install directory, and it runs that removal first.
        Write-Host "'$softwareName' was unregistered, but files remain in $installDir."
        $exitCode = 1
    } else {
        Write-Host "'$softwareName' was removed."
    }
}

} catch {
    Write-Host "Error: $_"
    $exitCode = 1
}

Exit $exitCode
