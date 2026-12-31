# The x64 and ARM64 builds share a software title, so fall back to the ARM64
# entry when the x64 one isn't installed.
$machineKeys = @(
 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\{1287CAD5-7C8D-410D-88B9-0D1EE4A83FF2}_is1',
 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\{0AEDB616-9614-463B-97D7-119DD86CCA64}_is1'
)
$timeoutSeconds = 300
$exitCode = 0

try {

$key = $machineKeys |
    ForEach-Object { Get-ItemProperty -Path $_ -ErrorAction SilentlyContinue } |
    Select-Object -First 1
if (-not $key) {
    throw "Visual Studio Code Insiders uninstall entry not found."
}

if ($key.UninstallString -match '^\s*"([^"]+)"\s*(.*)$') {
    $exePath = $matches[1]
} elseif ($key.UninstallString -match '(?i)^\s*(.+?\.exe)\s*(.*)$') {
    $exePath = $matches[1]
} else {
    throw "Could not parse uninstall command: $($key.UninstallString)"
}
$uninstallArgs = "/VERYSILENT /SUPPRESSMSGBOXES /NORESTART"

# The uninstaller can't remove files Visual Studio Code Insiders has open, so
# stop it first. Unsaved changes are lost.
$installDir = Split-Path -Parent $exePath
Get-CimInstance Win32_Process -ErrorAction SilentlyContinue |
    Where-Object { $_.ExecutablePath -and $_.ExecutablePath.StartsWith("$installDir\", [System.StringComparison]::OrdinalIgnoreCase) } |
    ForEach-Object {
        Write-Host "Stopping $($_.Name) (PID $($_.ProcessId))."
        Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue
    }

Write-Host "Uninstall command: $exePath"
Write-Host "Uninstall args: $uninstallArgs"
$process = Start-Process -FilePath $exePath -ArgumentList $uninstallArgs -PassThru -Wait
$exitCode = $process.ExitCode
Write-Host "Uninstall exit code: $exitCode"

# 3010 (reboot required) and 1641 (reboot initiated) are successful uninstalls.
if ($exitCode -eq 3010 -or $exitCode -eq 1641) { $exitCode = 0 }

if ($exitCode -eq 0) {
    # Inno's uninstaller finishes from a copy in %TEMP%, so wait for the
    # uninstall entry to clear.
    $stopWatch = [Diagnostics.Stopwatch]::StartNew()
    while ((Test-Path -LiteralPath $key.PSPath) -and $stopWatch.Elapsed.TotalSeconds -lt $timeoutSeconds) {
        Start-Sleep -Seconds 2
    }
    if (Test-Path -LiteralPath $key.PSPath) {
        Write-Host "Could not confirm Visual Studio Code Insiders was removed."
        $exitCode = 1
    }
}

} catch {
    Write-Host "Error: $_"
    $exitCode = 1
}

Exit $exitCode
