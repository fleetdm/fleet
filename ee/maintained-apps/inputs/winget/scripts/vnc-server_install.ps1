# Learn more about .exe install scripts:
# http://fleetdm.com/learn-more-about/exe-install-scripts
#
# RealVNC Server's installer wraps an MSI that always installs machine-wide.
# It passes its arguments to msiexec, and only the exact switch /qn skips its
# language-selection dialog; /quiet or /S would leave the install waiting.

$exeFilePath = "${env:INSTALLER_PATH}"

# 3010 = success, reboot required; 1641 = success, reboot initiated
$expectedExitCodes = @(0, 1641, 3010)

try {
    if (-not (Test-Path $exeFilePath)) {
        Write-Host "Error: Installer file not found at: $exeFilePath"
        Exit 1
    }

    $processOptions = @{
        FilePath = "$exeFilePath"
        ArgumentList = "/qn /norestart"
        PassThru = $true
        Wait = $true
        NoNewWindow = $true
    }

    $process = Start-Process @processOptions
    $exitCode = $process.ExitCode
    Write-Host "Install exit code: $exitCode"

    if (-not ($expectedExitCodes -contains $exitCode)) {
        Exit $exitCode
    }

    $uninstallPaths = @(
        'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*',
        'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'
    )
    $registered = @(Get-ItemProperty $uninstallPaths -ErrorAction SilentlyContinue |
        Where-Object { $_.DisplayName -like "RealVNC Server *" -and $_.Publisher -eq "RealVNC" })
    if ($registered.Count -eq 0) {
        Write-Host "Error: installer exited $exitCode but RealVNC Server isn't registered in Programs and Features"
        Exit 1
    }
    Write-Host "Installed: $($registered[0].DisplayName) $($registered[0].DisplayVersion)"

    Exit 0

} catch {
    Write-Host "Error: $_"
    Exit 1
}
