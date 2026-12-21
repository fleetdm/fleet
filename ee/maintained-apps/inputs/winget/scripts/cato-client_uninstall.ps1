# Uninstalls every Cato Client version by its UpgradeCode. The MSI removes the
# Cato Networks VPN adapter but leaves its driver package, the CatoNetworksVPN
# kernel service and catonetworksvpn.sys, so this script removes them once
# Cato Client is gone.
$ErrorActionPreference = 'Stop'
$upgradeCode = '{E72B4A8E-159B-4616-BEEB-A517E8F32151}'
$serviceName = 'CatoNetworksVPN'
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
    Write-Output "Cato Client is still installed; leaving the $serviceName driver in place."
    Exit 1603
}

$ErrorActionPreference = 'Continue'

$packages = @(Get-WindowsDriver -Online -ErrorAction SilentlyContinue | Where-Object {
    (Split-Path -Leaf $_.OriginalFileName) -eq 'catonetworksvpn.inf' -and $_.ProviderName -eq 'Cato Networks VPN Provider'
})
foreach ($package in $packages) {
    Write-Output "Removing driver package $($package.Driver) (catonetworksvpn.inf $($package.Version))."
    & pnputil.exe /delete-driver $package.Driver /uninstall /force | Out-Null
    Write-Output "pnputil exited $LASTEXITCODE."
}

$serviceKey = "HKLM:\SYSTEM\CurrentControlSet\Services\$serviceName"
$driverFile = Join-Path $env:SystemRoot 'System32\drivers\catonetworksvpn.sys'
if (Test-Path -LiteralPath $serviceKey) {
    $imagePath = (Get-ItemProperty -LiteralPath $serviceKey -ErrorAction SilentlyContinue).ImagePath
    if ($imagePath -notmatch '(?i)(^|\\)drivers\\catonetworksvpn\.sys$') {
        Write-Output "Leaving the $serviceName service: its ImagePath is '$imagePath'."
        Exit 0
    }
    Write-Output "Deleting the $serviceName service."
    & sc.exe stop $serviceName 2>&1 | Out-Null
    & sc.exe delete $serviceName 2>&1 | Out-Null
}
if (Test-Path -LiteralPath $driverFile) {
    Remove-Item -LiteralPath $driverFile -Force -ErrorAction SilentlyContinue
}
if (Test-Path -LiteralPath $driverFile) {
    Add-Type -Namespace FleetCato -Name Native -MemberDefinition '[DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)] public static extern bool MoveFileEx(string existing, string replacement, int flags);'
    if ([FleetCato.Native]::MoveFileEx($driverFile, $null, 4)) {  # MOVEFILE_DELAY_UNTIL_REBOOT
        Write-Output "$driverFile is in use; it will be deleted at the next restart."
    } else {
        Write-Output "Couldn't delete $driverFile."
    }
}

$serviceLeft = (Test-Path -LiteralPath $serviceKey) -and
    -not (Get-ItemProperty -LiteralPath $serviceKey -Name DeleteFlag -ErrorAction SilentlyContinue)
if ($serviceLeft) {
    Write-Output "Error: the $serviceName service is still registered."
    Exit 1
}
Exit 0
