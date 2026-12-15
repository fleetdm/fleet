$exeFilePath = "${env:INSTALLER_PATH}"
$timeoutSeconds = 600

function Stop-ProcessTree {
    param([int]$ParentId)
    Get-CimInstance Win32_Process -Filter "ParentProcessId = $ParentId" -ErrorAction SilentlyContinue |
        ForEach-Object { Stop-ProcessTree -ParentId $_.ProcessId }
    Stop-Process -Id $ParentId -Force -ErrorAction SilentlyContinue
}

try {

# With the app open, the installer waits on a prompt that can't be answered
# from SYSTEM and never exits. Unsaved work in the app is lost.
$installDirs = @("${env:ProgramFiles}\Another\Another Redis Desktop Manager\")
foreach ($p in @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall',
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall'
)) {
    Get-ItemProperty "$p\*" -ErrorAction SilentlyContinue | Where-Object {
        $_.DisplayName -like "Another Redis Desktop Manager*"
    } | ForEach-Object {
        $location = $_.InstallLocation
        if (-not $location -and $_.UninstallString -match '^\s*"?([^"]+?)\\[^\\"]+\.exe') {
            $location = $matches[1]
        }
        if ($location) { $installDirs += $location.Trim().Trim('"').TrimEnd('\') + '\' }
    }
}

$running = @(Get-Process -ErrorAction SilentlyContinue | Where-Object {
    $path = $_.Path
    $_.Name -eq 'Another Redis Desktop Manager' -or
        ($path -and ($installDirs | Where-Object { $path.StartsWith($_, [StringComparison]::OrdinalIgnoreCase) }))
})
foreach ($proc in $running) {
    Write-Host "Stopping $($proc.Name) (PID $($proc.Id)) before installing."
    Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
}
$running | Wait-Process -Timeout 30 -ErrorAction SilentlyContinue

$process = Start-Process -FilePath "$exeFilePath" -ArgumentList "/S", "/ALLUSERS" -PassThru -NoNewWindow
# Reading Handle keeps ExitCode available after WaitForExit(ms).
$null = $process.Handle

if (-not $process.WaitForExit($timeoutSeconds * 1000)) {
    Stop-ProcessTree -ParentId $process.Id
    Write-Host "Error: the installer didn't finish within $($timeoutSeconds / 60) minutes and was stopped. It may be waiting on a prompt, for example because the app was reopened during the install."
    Exit 1
}
$process.WaitForExit()

$exitCode = $process.ExitCode
Write-Host "Install exit code: $exitCode"
if ($null -eq $exitCode) { $exitCode = 1 }
if (@(0, 3010, 1641) -contains $exitCode) { $exitCode = 0 }
Exit $exitCode

} catch {
    Write-Host "Error: $_"
    Exit 1
}
