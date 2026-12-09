# Uninstalls Headlamp (Machine)
# Closes running Headlamp processes before uninstalling to prevent locked files and rollback leftovers

# Each release has a new ProductCode, so uninstall whatever version is
# installed by resolving it from the stable UpgradeCode.
$ErrorActionPreference = 'Stop'
$upgradeCode = '{B5678886-26A5-4A15-8513-17D67AAEAF68}'
$timeoutSeconds = 300  # 5 minute timeout per product

# MSI exit codes that indicate success. 3010 = ERROR_SUCCESS_REBOOT_REQUIRED,
# 1641 = ERROR_SUCCESS_REBOOT_INITIATED. Treat these as success rather than failure.
$successCodes = @(0, 3010, 1641)

# Close any running Headlamp processes before invoking msiexec
Get-Process -Name "Headlamp", "headlamp-server" -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
Start-Sleep -Seconds 2

$inst = New-Object -ComObject "WindowsInstaller.Installer"

foreach ($product_code in $inst.RelatedProducts($upgradeCode)) {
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

# All uninstalls succeeded; exit success
Exit 0
