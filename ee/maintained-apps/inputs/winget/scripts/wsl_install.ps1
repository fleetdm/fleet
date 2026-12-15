# Learn more about .msi install scripts:
# http://fleetdm.com/learn-more-about/msi-install-scripts
#
# Running this MSI over the same version turns into a maintenance-mode reconfigure,
# where WSL's ValidateInstall custom action fails with 1603. Its Upgrade table also
# has no maximum version, so it would downgrade a newer WSL. Skip the install when
# the same or a newer version is already registered under the WSL UpgradeCode.

$msiFilePath = "${env:INSTALLER_PATH}"
$logFile = "${env:TEMP}/fleet-install-software.log"
$upgradeCode = "{6D5B792B-1EDC-4DE9-8EAD-201B820F8E82}"

# 3010 = ERROR_SUCCESS_REBOOT_REQUIRED, 1641 = ERROR_SUCCESS_REBOOT_INITIATED.
$successCodes = @(0, 3010, 1641)

try {

$inst = New-Object -ComObject "WindowsInstaller.Installer"

$db = $inst.OpenDatabase($msiFilePath, 0)
$view = $db.OpenView("SELECT ``Value`` FROM ``Property`` WHERE ``Property`` = 'ProductVersion'")
$view.Execute()
$record = $view.Fetch()
$msiVersion = [version]$record.StringData(1)
$view.Close()
[void][System.Runtime.InteropServices.Marshal]::ReleaseComObject($view)
[void][System.Runtime.InteropServices.Marshal]::ReleaseComObject($db)

foreach ($productCode in $inst.RelatedProducts($upgradeCode)) {
    $installedVersion = $null
    if ([version]::TryParse($inst.ProductInfo($productCode, "VersionString"), [ref]$installedVersion) -and
        $installedVersion -ge $msiVersion) {
        Write-Host "Windows Subsystem for Linux $installedVersion is already installed ($productCode); installer is $msiVersion. Skipping."
        Exit 0
    }
}

$installProcess = Start-Process msiexec.exe `
  -ArgumentList "/quiet /norestart /lv `"${logFile}`" /i `"${msiFilePath}`"" `
  -PassThru -Verb RunAs -Wait

Get-Content $logFile -Tail 500

if ($successCodes -contains $installProcess.ExitCode) {
  Exit 0
}

Exit $installProcess.ExitCode

} catch {
  Write-Host "Error: $_"
  Exit 1
}
