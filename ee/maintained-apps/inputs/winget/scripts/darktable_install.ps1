# Learn more about .exe install scripts:
# http://fleetdm.com/learn-more-about/exe-install-scripts
#
# darktable uses an Inno Setup installer: it needs /VERYSILENT (/S does nothing)
# and installs for all users when elevated. Some versions keep running after a
# silent install, so this script waits for Setup's log to report success, then
# stops Setup. Setup removes the old version before installing the new one, which
# breaks darktable if it's open, so this script force-quits darktable first.

$exeFilePath = "${env:INSTALLER_PATH}"

$timeoutSeconds = 540
$pollIntervalSeconds = 5

$registryUninstallPaths = @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*',
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'
)

function Get-DarktableEntry {
    Get-ItemProperty -Path $registryUninstallPaths -ErrorAction SilentlyContinue |
        Where-Object {
            ($_.DisplayName -eq 'darktable' -or $_.DisplayName -like 'darktable *') -and
            ($_.Publisher -like '*darktable*')
        } |
        Select-Object -First 1
}

function Test-SetupSucceeded {
    param([string]$LogPath)
    # Case-sensitive: a rollback logs "Uninstallation process succeeded."
    [bool](Select-String -LiteralPath $LogPath -Pattern 'Installation process succeeded.' -SimpleMatch -CaseSensitive -Quiet -ErrorAction SilentlyContinue)
}

function Get-DarktableProcess {
    $entry = Get-DarktableEntry
    $registeredDir = $entry.InstallLocation
    # Versions before 5.6 only registered the path to Uninstall.exe.
    if (-not $registeredDir -and $entry.UninstallString -match '^"?([A-Za-z]:\\[^"]+)\\[^"\\]+\.exe') {
        $registeredDir = Join-Path $matches[1] 'bin'
    }
    $installDirs = @($registeredDir, "$env:ProgramFiles\darktable", "${env:ProgramFiles(x86)}\darktable") |
        Where-Object { $_ } | ForEach-Object { $_.TrimEnd('\') + '\' }
    Get-Process -ErrorAction SilentlyContinue | Where-Object {
        $path = $_.Path
        $path -and ($installDirs | Where-Object { $path.StartsWith($_, [StringComparison]::OrdinalIgnoreCase) })
    }
}

# Setup runs in a child process, and both hold a lock on the installer file.
function Stop-ProcessTree {
    param([int]$ParentId)
    Get-CimInstance Win32_Process -Filter "ParentProcessId = $ParentId" -ErrorAction SilentlyContinue |
        ForEach-Object { Stop-ProcessTree -ParentId $_.ProcessId }
    Stop-Process -Id $ParentId -Force -ErrorAction SilentlyContinue
}

try {
    if (-not (Test-Path -LiteralPath $exeFilePath)) {
        Write-Host "Error: Installer file not found at: $exeFilePath"
        Exit 1
    }

    $running = @(Get-DarktableProcess)
    if ($running) {
        Write-Host "Stopping darktable: $(($running.Name | Select-Object -Unique) -join ', ')"
        $running | Stop-Process -Force -ErrorAction SilentlyContinue
        $running | Wait-Process -Timeout 30 -ErrorAction SilentlyContinue
        if (Get-DarktableProcess) {
            Write-Host "Error: darktable is still running, so it wasn't updated"
            Exit 1
        }
    }

    $logPath = Join-Path (Split-Path -Parent $exeFilePath) "darktable-setup-$([guid]::NewGuid()).log"

    $processOptions = @{
        FilePath = "$exeFilePath"
        ArgumentList = "/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /LOG=`"$logPath`""
        PassThru = $true
    }

    $process = Start-Process @processOptions
    # Reading the handle now keeps ExitCode available after Setup exits.
    $null = $process.Handle
    Write-Host "Launched darktable installer (PID: $($process.Id))"

    $stopwatch = [Diagnostics.Stopwatch]::StartNew()
    while (-not $process.HasExited -and $stopwatch.Elapsed.TotalSeconds -lt $timeoutSeconds) {
        if (Test-SetupSucceeded $logPath) { break }
        Start-Sleep -Seconds $pollIntervalSeconds
    }
    $elapsed = [int]$stopwatch.Elapsed.TotalSeconds

    $exitCode = 1
    if (Test-SetupSucceeded $logPath) {
        Write-Host "Setup finished installing darktable after ${elapsed}s"
        # Leave Setup time to exit on its own before stopping it.
        if (-not $process.WaitForExit(15000)) {
            Stop-ProcessTree -ParentId $process.Id
            Write-Host "Stopped the installer process, which was still running"
        }
        $entry = Get-DarktableEntry
        if ($entry) {
            Write-Host "Registered in Programs and Features: $($entry.DisplayName)"
            $exitCode = 0
        } else {
            Write-Host "Error: darktable isn't registered in Programs and Features"
        }
    } elseif ($process.HasExited) {
        Write-Host "Error: Setup exited with code $($process.ExitCode) after ${elapsed}s without installing darktable"
        if ($process.ExitCode) { $exitCode = $process.ExitCode }
    } else {
        Write-Host "Error: Setup didn't finish within ${timeoutSeconds}s"
        Stop-ProcessTree -ParentId $process.Id
    }

    if ($exitCode -ne 0) {
        Get-Content -LiteralPath $logPath -Tail 100 -ErrorAction SilentlyContinue
    }
    Remove-Item -LiteralPath $logPath -Force -ErrorAction SilentlyContinue

    # Windows PowerShell exits 0 for codes above Int32.MaxValue.
    if ($exitCode -gt [int]::MaxValue) { $exitCode = 1 }
    Exit $exitCode

} catch {
    Write-Host "Error: $_"
    Exit 1
}
