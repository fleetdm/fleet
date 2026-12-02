# The Poly Studio MSI is a chainer that installs two other MSIs and doesn't stay
# registered itself, so uninstall those by their own upgrade codes. Poly Lens
# Desktop uses the same Lens Control Service, so leave it when Poly Lens is installed.
$ErrorActionPreference = 'Stop'
$inst = New-Object -ComObject "WindowsInstaller.Installer"
$timeoutSeconds = 300  # 5 minute timeout per product

$polyStudioUpgradeCode = '{F2DF66E0-0805-11EB-ADC1-0242AC120002}'
$lensControlServiceUpgradeCode = '{8CADC38F-F0FB-43AF-9AB1-187665C977AE}'

# MSI exit codes that indicate success. 3010 = ERROR_SUCCESS_REBOOT_REQUIRED,
# 1641 = ERROR_SUCCESS_REBOOT_INITIATED. Treat these as success rather than failure.
$successCodes = @(0, 3010, 1641)

function Uninstall-Related([string]$upgradeCode) {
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
        Write-Output "Uninstalled $product_code"
    }
}

Uninstall-Related $polyStudioUpgradeCode

$polyLens = Get-ItemProperty -Path @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*',
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'
) -ErrorAction SilentlyContinue | Where-Object {
    $_.DisplayName -like 'Poly Lens*' -and $_.DisplayName -ne 'Poly Lens Control Service'
}
if ($polyLens) {
    Write-Output "Keeping Poly Lens Control Service, which $(@($polyLens)[0].DisplayName) also uses."
} else {
    Uninstall-Related $lensControlServiceUpgradeCode
}

Exit 0
