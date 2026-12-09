$ErrorActionPreference = 'Stop'
$upgradeCode = '{2FD40FAD-D083-4B73-9315-462CB1D8F2BF}'
$timeoutSeconds = 300  # 5 minute timeout per product
$helperGraceSeconds = 30

# 3010 = reboot required, 1641 = reboot initiated
$successCodes = @(0, 3010, 1641)

# Camera Hub's MSI runs "Camera Hub.exe --pre-uninstall --quit" during
# uninstall, which never exits when run by Fleet and blocks msiexec. The MSI
# ignores that step's result, so it's stopped after a grace period.
function Get-PreUninstallHelpers {
    @(Get-CimInstance Win32_Process -Filter "Name = 'Camera Hub.exe'" -ErrorAction SilentlyContinue |
        Where-Object { $_.CommandLine -like '*--pre-uninstall*' })
}

$running = @(Get-CimInstance Win32_Process -Filter "Name = 'Camera Hub.exe'" -ErrorAction SilentlyContinue |
    Where-Object { $_.ExecutablePath })
$appDirs = @($running | ForEach-Object { Split-Path -Parent $_.ExecutablePath } | Sort-Object -Unique)
if ($appDirs.Count) {
    Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Where-Object {
        $_.ExecutablePath -and ($appDirs -contains (Split-Path -Parent $_.ExecutablePath))
    } | ForEach-Object {
        Write-Output "Stopping $($_.Name) (PID $($_.ProcessId))."
        Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue
    }
}

$inst = New-Object -ComObject "WindowsInstaller.Installer"
foreach ($product_code in $inst.RelatedProducts($upgradeCode)) {
    $process = Start-Process msiexec -ArgumentList @("/quiet", "/x", $product_code, "/norestart") -PassThru
    $null = $process.Handle
    $stopwatch = [Diagnostics.Stopwatch]::StartNew()

    while (-not $process.WaitForExit(5000)) {
        foreach ($helper in Get-PreUninstallHelpers) {
            if (((Get-Date) - $helper.CreationDate).TotalSeconds -ge $helperGraceSeconds) {
                Write-Output "Stopping Camera Hub pre-uninstall step (PID $($helper.ProcessId))."
                Stop-Process -Id $helper.ProcessId -Force -ErrorAction SilentlyContinue
            }
        }
        if ($stopwatch.Elapsed.TotalSeconds -ge $timeoutSeconds) {
            Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
            Write-Output "Uninstall for $($product_code) timed out after $timeoutSeconds seconds."
            Exit 1603  # ERROR_UNINSTALL_FAILURE
        }
    }

    if ($successCodes -notcontains $process.ExitCode) {
        Write-Output "Uninstall for $($product_code) exited $($process.ExitCode)"
        Exit $process.ExitCode
    }
}

Exit 0
