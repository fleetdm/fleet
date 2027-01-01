# Learn more about uninstall scripts:
# http://fleetdm.com/learn-more-about/uninstall-scripts
#
# Texmaker's upgrade code can change between versions, so this script finds every
# installed version by name instead.

$timeoutSeconds = 300  # 5 minute timeout per version
# The x64 MSI registers in the 32-bit view
$uninstallKeys = @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall',
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall'
)
# 3010 = reboot required, 1641 = reboot initiated
$successCodes = @(0, 3010, 1641)

try {

$installed = @(Get-ChildItem $uninstallKeys -ErrorAction SilentlyContinue |
    Get-ItemProperty -ErrorAction SilentlyContinue |
    Where-Object { $_.DisplayName -like 'Texmaker * (64-bit)' -and $_.Publisher -eq 'Texmaker' -and $_.WindowsInstaller -eq 1 })

foreach ($entry in $installed) {
    $process = Start-Process msiexec.exe -ArgumentList "/quiet /norestart /x $($entry.PSChildName)" -PassThru -ErrorAction Stop

    if (-not $process.WaitForExit($timeoutSeconds * 1000)) {
        Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
        Write-Host "Timed out uninstalling $($entry.DisplayName)"
        Exit 1603  # ERROR_INSTALL_FAILURE
    }

    Write-Host "Uninstall for $($entry.DisplayName) exited $($process.ExitCode)"
    if ($successCodes -notcontains $process.ExitCode) {
        Exit $process.ExitCode
    }
}

Exit 0

} catch {
    Write-Host "Error: $_"
    Exit 1
}
