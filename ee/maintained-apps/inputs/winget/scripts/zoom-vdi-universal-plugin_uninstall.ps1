# Uninstalls every product with the Zoom VDI Universal Plugin upgrade code (x64 and ARM64).
#
# Right after the plugin's MSI finishes, it starts a separate install of Zoom VDI Plugin
# Management, an updater that can also run its own installs later. While either runs,
# msiexec returns 1618 (another installation is in progress), so retry that code for a while.
$ErrorActionPreference = 'Stop'
$inst = New-Object -ComObject "WindowsInstaller.Installer"
$timeoutSeconds = 300  # 5 minute timeout per product
$busyRetrySeconds = 120

# MSI exit codes that indicate success. 3010 = ERROR_SUCCESS_REBOOT_REQUIRED,
# 1641 = ERROR_SUCCESS_REBOOT_INITIATED. Treat these as success rather than failure.
$successCodes = @(0, 3010, 1641)

foreach ($product_code in $inst.RelatedProducts('{E990B747-B972-42A2-8224-1145C2FF46B0}')) {
    $retryUntil = (Get-Date).AddSeconds($busyRetrySeconds)
    while ($true) {
        $process = Start-Process msiexec -ArgumentList @("/quiet", "/x", $product_code, "/norestart") -PassThru
        # Reading Handle now keeps ExitCode available after WaitForExit(timeout).
        $null = $process.Handle

        if (-not $process.WaitForExit($timeoutSeconds * 1000)) {
            Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
            Exit 1603  # ERROR_UNINSTALL_FAILURE
        }

        if ($process.ExitCode -ne 1618 -or (Get-Date) -ge $retryUntil) { break }
        Write-Output "Another installation is in progress; retrying the uninstall of $product_code."
        Start-Sleep -Seconds 5
    }

    if ($successCodes -notcontains $process.ExitCode) {
        Write-Output "Uninstall for $($product_code) exited $($process.ExitCode)"
        Exit $process.ExitCode
    }
}

# All uninstalls succeeded; exit success
Exit 0
