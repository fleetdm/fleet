# Uninstalls every CrashPlan version by its UpgradeCode. CrashPlan registers a
# CrashPlanTray startup entry for all users after install, and the MSI only
# removes the per-user one, so this script removes it once CrashPlan is gone.
$ErrorActionPreference = 'Stop'
$upgradeCode = '{113B48D9-4965-4FAA-A583-A61ADAE58355}'
$valueName = 'CrashPlanTray'
$timeoutSeconds = 300  # 5 minute timeout per product

# 3010 = reboot required, 1641 = reboot initiated
$successCodes = @(0, 3010, 1641)

$inst = New-Object -ComObject "WindowsInstaller.Installer"
foreach ($product_code in $inst.RelatedProducts($upgradeCode)) {
    $process = Start-Process msiexec -ArgumentList @("/quiet", "/x", $product_code, "/norestart") -PassThru

    $completed = $process.WaitForExit($timeoutSeconds * 1000)

    if (-not $completed) {
        Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
        Exit 1603  # ERROR_UNINSTALL_FAILURE
    }

    if ($successCodes -notcontains $process.ExitCode) {
        Write-Output "Uninstall for $($product_code) exited $($process.ExitCode)"
        Exit $process.ExitCode
    }
}

if (@($inst.RelatedProducts($upgradeCode)).Count) {
    Write-Output "CrashPlan is still installed; leaving the $valueName startup entry in place."
    Exit 1603
}

$ErrorActionPreference = 'Continue'

$runKeys = @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Run',
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Run'
)
$exitCode = 0
foreach ($key in $runKeys) {
    $command = [string](Get-ItemProperty -LiteralPath $key -Name $valueName -ErrorAction SilentlyContinue).$valueName
    if (-not $command) { continue }
    if ($command -notmatch '(?i)\\CrashPlanDesktop\.exe\b') {
        Write-Output "Leaving the $valueName startup entry in $key`: it runs '$command'."
        continue
    }
    Write-Output "Removing the $valueName startup entry from $key."
    Remove-ItemProperty -LiteralPath $key -Name $valueName -ErrorAction SilentlyContinue
    if ((Get-ItemProperty -LiteralPath $key -Name $valueName -ErrorAction SilentlyContinue).$valueName) {
        Write-Output "Error: couldn't remove the $valueName startup entry from $key."
        $exitCode = 1
    }
}

# Set when someone turns the entry off or on in Task Manager's Startup apps.
foreach ($key in @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run',
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run32')) {
    if ($null -ne (Get-ItemProperty -LiteralPath $key -Name $valueName -ErrorAction SilentlyContinue)) {
        Remove-ItemProperty -LiteralPath $key -Name $valueName -ErrorAction SilentlyContinue
    }
}

Exit $exitCode
