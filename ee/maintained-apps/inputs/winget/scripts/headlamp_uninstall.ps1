# Closes Headlamp if it is running, then uninstalls it by finding all related
# product codes for its upgrade code.
#   0    = success
#   3010 = success, reboot required
#   1641 = success, reboot initiated

$ErrorActionPreference = 'Stop'
$inst = New-Object -ComObject "WindowsInstaller.Installer"
$timeoutSeconds = 300  # 5 minute timeout per product

$installDirs = @(Join-Path $env:ProgramFiles "Headlamp")
$uninstallKey = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall'
foreach ($key in Get-ChildItem $uninstallKey -ErrorAction SilentlyContinue | Where-Object { $_.PSChildName -like '*.msq' }) {
    $props = Get-ItemProperty $key.PSPath -ErrorAction SilentlyContinue
    if ($props.Publisher -eq 'Kinvolk' -and $props.DisplayName -like 'Headlamp*' -and $props.InstallPath) {
        $installDirs += $props.InstallPath
    }
}
$installDirs = @($installDirs | ForEach-Object { $_.TrimEnd('\') + '\' } | Sort-Object -Unique)

function Get-HeadlampProcesses {
    Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Where-Object {
        $proc = $_
        @('headlamp.exe', 'headlamp-server.exe') -contains $proc.Name.ToLowerInvariant() -and $proc.ExecutablePath -and
            @($installDirs | Where-Object { $proc.ExecutablePath.StartsWith($_, [System.StringComparison]::OrdinalIgnoreCase) }).Count -gt 0
    }
}

# Files still held by a running Headlamp survive the uninstall, so stop it first.
$running = @(Get-HeadlampProcesses)
if ($running.Count -gt 0) {
    Write-Host "Stopping $($running.Count) Headlamp process(es)"
    foreach ($proc in $running) {
        Stop-Process -Id $proc.ProcessId -Force -ErrorAction SilentlyContinue
    }
    $stopwatch = [System.Diagnostics.Stopwatch]::StartNew()
    while (@(Get-HeadlampProcesses).Count -gt 0 -and $stopwatch.Elapsed.TotalSeconds -lt 30) {
        Start-Sleep -Milliseconds 500
    }
    if (@(Get-HeadlampProcesses).Count -gt 0) {
        Write-Host "Headlamp is still running"
        Exit 1603  # ERROR_UNINSTALL_FAILURE
    }
}

foreach ($product_code in $inst.RelatedProducts('{B5678886-26A5-4A15-8513-17D67AAEAF68}')) {
    $process = Start-Process msiexec -ArgumentList @("/quiet", "/x", $product_code, "/norestart") -PassThru
    # Reading Handle now keeps ExitCode available after WaitForExit(timeout).
    $null = $process.Handle

    if (-not $process.WaitForExit($timeoutSeconds * 1000)) {
        Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
        Exit 1603  # ERROR_UNINSTALL_FAILURE
    }

    Write-Host "Uninstall for $product_code exited $($process.ExitCode)"
    if (@(0, 3010, 1641) -notcontains $process.ExitCode) {
        Exit $process.ExitCode
    }
}

Exit 0
