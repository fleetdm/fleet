# Uninstalls every Dropbox version by its UpgradeCode. Dropbox installs its
# DbxSvc service from a driver package (dbx.inf) that its uninstaller leaves
# behind, so once no Dropbox install remains on the host for any user, this
# script removes that package and the service.
$ErrorActionPreference = 'Stop'
$upgradeCode = '{CC46080E-4C33-4981-859A-BBA2F780F31E}'
$serviceName = 'DbxSvc'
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

$ErrorActionPreference = 'Continue'

# Dropbox can also be installed per user; DbxSvc serves those installs too.
$uninstallRoots = @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall',
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall'
)
Get-ChildItem Registry::HKEY_USERS -ErrorAction SilentlyContinue | ForEach-Object {
    $uninstallRoots += "Registry::$($_.Name)\Software\Microsoft\Windows\CurrentVersion\Uninstall"
}
$remaining = @(Get-ChildItem -Path $uninstallRoots -ErrorAction SilentlyContinue |
    ForEach-Object { Get-ItemProperty $_.PSPath -ErrorAction SilentlyContinue } |
    Where-Object { $_.DisplayName -eq 'Dropbox' -and $_.Publisher -like 'Dropbox*' })
if ($remaining.Count) {
    Write-Output "Dropbox is still installed ($($remaining.Count) uninstall entries); leaving $serviceName in place."
    Exit 0
}

$packages = @(Get-WindowsDriver -Online -ErrorAction SilentlyContinue | Where-Object {
    (Split-Path -Leaf $_.OriginalFileName) -eq 'dbx.inf' -and $_.ProviderName -like 'Dropbox*'
})
foreach ($package in $packages) {
    Write-Output "Removing driver package $($package.Driver) (dbx.inf $($package.Version))."
    & pnputil.exe /delete-driver $package.Driver /uninstall /force | Out-Null
    Write-Output "pnputil exited $LASTEXITCODE."
}

$serviceKey = "HKLM:\SYSTEM\CurrentControlSet\Services\$serviceName"
$serviceExe = Join-Path $env:SystemRoot 'System32\DbxSvc.exe'
if (Test-Path -LiteralPath $serviceKey) {
    $imagePath = (Get-ItemProperty -LiteralPath $serviceKey -ErrorAction SilentlyContinue).ImagePath
    if ($imagePath -notmatch '(?i)\\System32\\DbxSvc\.exe"?$') {
        Write-Output "Leaving the $serviceName service: its ImagePath is '$imagePath'."
        Exit 0
    }
    Write-Output "Deleting the $serviceName service."
    & sc.exe stop $serviceName 2>&1 | Out-Null
    & sc.exe delete $serviceName 2>&1 | Out-Null
}
for ($i = 0; $i -lt 10 -and (Test-Path -LiteralPath $serviceExe); $i++) {
    Remove-Item -LiteralPath $serviceExe -Force -ErrorAction SilentlyContinue
    if (Test-Path -LiteralPath $serviceExe) { Start-Sleep -Seconds 1 }
}
if (Test-Path -LiteralPath $serviceExe) {
    Write-Output "Couldn't delete $serviceExe."
}

$serviceLeft = (Test-Path -LiteralPath $serviceKey) -and
    -not (Get-ItemProperty -LiteralPath $serviceKey -Name DeleteFlag -ErrorAction SilentlyContinue)
if ($serviceLeft) {
    Write-Output "Error: the $serviceName service is still registered."
    Exit 1
}
Exit 0
