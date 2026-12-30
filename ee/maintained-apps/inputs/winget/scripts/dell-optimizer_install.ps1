# Learn more about .exe install scripts:
# http://fleetdm.com/learn-more-about/exe-install-scripts

# Dell Update Package wrapping an InstallShield Suite setup. /s runs it
# silently and never reboots (only /r would). Exit 2 means a reboot is needed
# to finish; 3 means the same or a newer version is already installed.

$exeFilePath = "${env:INSTALLER_PATH}"
$softwareName = "Dell Optimizer"
$publisher = "Dell Technologies Inc."
$expectedExitCodes = @(0, 2, 1641, 3010)

$logDir = Join-Path ([IO.Path]::GetTempPath()) ("fleet-dell-optimizer-" + [guid]::NewGuid().ToString("N"))
$logPath = Join-Path $logDir "install.log"

function Test-Registered {
    $paths = @(
        'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*',
        'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'
    )
    $entry = Get-ItemProperty -Path $paths -ErrorAction SilentlyContinue |
        Where-Object { $_.DisplayName -eq $softwareName -and $_.Publisher -eq $publisher } |
        Select-Object -First 1
    return [bool]$entry
}

$exitCode = 1
try {
    New-Item -ItemType Directory -Path $logDir -Force -ErrorAction Stop | Out-Null

    $process = Start-Process -FilePath $exeFilePath -ArgumentList "/s /l=`"$logPath`"" -PassThru -Wait
    $exitCode = $process.ExitCode
    Write-Host "Install exit code: $exitCode"

    if ($exitCode -eq 3 -and (Test-Registered)) {
        Write-Host "$softwareName is already installed at this version or newer."
        $exitCode = 0
    } elseif ($expectedExitCodes -contains $exitCode) {
        # The setup can return before its last parcel registers the product.
        $sw = [Diagnostics.Stopwatch]::StartNew()
        while (-not (Test-Registered) -and $sw.Elapsed.TotalSeconds -lt 120) {
            Start-Sleep -Seconds 5
        }
        if (Test-Registered) {
            $exitCode = 0
        } else {
            Write-Host "Installer exited $($process.ExitCode) but $softwareName isn't registered."
            $exitCode = 1
        }
    }

    if ($exitCode -ne 0 -and (Test-Path $logPath)) {
        Write-Host "--- Dell Update Package log ---"
        Get-Content -Path $logPath -Tail 60 -ErrorAction SilentlyContinue | Write-Host
    }
} catch {
    Write-Host "Error: $_"
    $exitCode = 1
} finally {
    Remove-Item -Path $logDir -Recurse -Force -ErrorAction SilentlyContinue
}

if ($exitCode -gt [int]::MaxValue -or $exitCode -lt 0) { $exitCode = 1 }
Exit $exitCode
