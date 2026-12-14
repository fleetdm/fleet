$ErrorActionPreference = 'Stop'
$upgradeCode = '{2FD40FAD-D083-4B73-9315-462CB1D8F2BF}'
$serviceName = 'ElgatoVirtualCamera'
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

if (@($inst.RelatedProducts($upgradeCode)).Count) {
    Write-Output "Camera Hub is still installed; leaving the $serviceName driver in place."
    Exit 1603
}

# The MSI installs the Elgato Virtual Camera with "devcon install" but its
# uninstall only removes the device, leaving the driver package, the
# ElgatoVirtualCamera kernel service and its .sys behind.
$ErrorActionPreference = 'Continue'
$failed = $false

$packages = @(Get-WindowsDriver -Online -ErrorAction SilentlyContinue | Where-Object {
    (Split-Path -Leaf $_.OriginalFileName) -eq 'elgatovirtualcamera.inf' -and "$($_.ProviderName)".Trim() -eq 'Elgato'
})
foreach ($package in $packages) {
    Write-Output "Removing driver package $($package.Driver) (elgatovirtualcamera.inf $($package.Version))."
    & pnputil.exe /delete-driver $package.Driver /uninstall /force | Out-Null
    Write-Output "pnputil exited $LASTEXITCODE."
    if ($LASTEXITCODE -notin 0, 3010) { $failed = $true }
}

$serviceKey = "HKLM:\SYSTEM\CurrentControlSet\Services\$serviceName"
$driverFile = Join-Path $env:SystemRoot 'System32\drivers\elgatovirtualcamera.sys'
if (Test-Path -LiteralPath $serviceKey) {
    $imagePath = (Get-ItemProperty -LiteralPath $serviceKey -ErrorAction SilentlyContinue).ImagePath
    if ($imagePath -notmatch '(?i)(^|\\)drivers\\elgatovirtualcamera\.sys$') {
        Write-Output "Leaving the $serviceName service: its ImagePath is '$imagePath'."
        Exit ([int]$failed)
    }
    Write-Output "Deleting the $serviceName service."
    & sc.exe stop $serviceName 2>&1 | Out-Null
    & sc.exe delete $serviceName 2>&1 | Out-Null
}
if (Test-Path -LiteralPath $driverFile) {
    Remove-Item -LiteralPath $driverFile -Force -ErrorAction SilentlyContinue
}
if (Test-Path -LiteralPath $driverFile) {
    Add-Type -Namespace FleetElgatoVcam -Name Native -MemberDefinition '[DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)] public static extern bool MoveFileEx(string existing, string replacement, int flags);'
    if ([FleetElgatoVcam.Native]::MoveFileEx($driverFile, [NullString]::Value, 4)) {  # MOVEFILE_DELAY_UNTIL_REBOOT
        Write-Output "$driverFile is in use; it will be deleted at the next restart."
    } else {
        Write-Output "Couldn't delete $driverFile."
        $failed = $true
    }
}

$serviceLeft = (Test-Path -LiteralPath $serviceKey) -and
    -not (Get-ItemProperty -LiteralPath $serviceKey -Name DeleteFlag -ErrorAction SilentlyContinue)
if ($serviceLeft) {
    Write-Output "Error: the $serviceName service is still registered."
    Exit 1
}
Exit ([int]$failed)
