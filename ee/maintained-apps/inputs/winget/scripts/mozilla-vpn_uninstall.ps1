# Fleet uninstalls app by finding all related product codes for the specified upgrade code
$ErrorActionPreference = 'Stop'
$inst = New-Object -ComObject "WindowsInstaller.Installer"
$timeoutSeconds = 300  # 5 minute timeout per product

# MSI exit codes that indicate success. 3010 = ERROR_SUCCESS_REBOOT_REQUIRED,
# 1641 = ERROR_SUCCESS_REBOOT_INITIATED. Treat these as success rather than failure.
$successCodes = @(0, 3010, 1641)

foreach ($product_code in $inst.RelatedProducts('{ABD1AA2B-11D7-4C4D-85EE-CC987D82A443}')) {
    $process = Start-Process msiexec -ArgumentList @("/quiet", "/x", $product_code, "/norestart") -PassThru

    # Wait for process with timeout
    $completed = $process.WaitForExit($timeoutSeconds * 1000)

    if (-not $completed) {
        Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
        Exit 1603  # ERROR_UNINSTALL_FAILURE
    }

    # If the uninstall failed, bail
    if ($successCodes -notcontains $process.ExitCode) {
        Write-Output "Uninstall for $($product_code) exited $($process.ExitCode)"
        Exit $process.ExitCode
    }
}

# Mozilla VPN registers its split-tunnel kernel driver as an auto-start service
# at runtime, and the MSI doesn't remove it. Left behind, it points at a
# deleted .sys file in the install folder.
$serviceName = 'MozillaVPNSplitTunnel'
$programFiles = if ($env:ProgramW6432) { $env:ProgramW6432 } else { $env:ProgramFiles }
$installDir = Join-Path $programFiles 'Mozilla\Mozilla VPN'
$imagePath = (Get-ItemProperty -Path "HKLM:\SYSTEM\CurrentControlSet\Services\$serviceName" -Name ImagePath -ErrorAction SilentlyContinue).ImagePath
if ($imagePath) {
    $driverPath = (($imagePath.Trim('"') -replace '/', '\') -replace '^\\\?\?\\', '')
    if ($driverPath.StartsWith("$installDir\", [System.StringComparison]::OrdinalIgnoreCase)) {
        & sc.exe stop $serviceName | Out-Null
        # If the driver can't be stopped now, delete still marks it for removal at the next reboot.
        & sc.exe delete $serviceName | Out-Null
        Write-Output "sc.exe delete $serviceName exited $LASTEXITCODE"
    } else {
        Write-Output "Leaving $serviceName in place: its ImagePath ($imagePath) is outside $installDir"
    }
}

Exit 0
