# Learn more about install scripts:
# http://fleetdm.com/learn-more-about/install-scripts
#
# Don't pass ISSETUPDRIVEN=1 to this MSI: it turns off the step that removes the
# previous version, which leaves both versions installed.

$logFile = "${env:TEMP}/fleet-install-software.log"
$upgradeCode = '{A5AAD2BA-F3EC-493D-B790-0055FD3767A7}'

# 3010 = reboot required, 1641 = reboot initiated
$successCodes = @(0, 3010, 1641)

try {

$installer = New-Object -ComObject "WindowsInstaller.Installer"
$database = $installer.OpenDatabase("${env:INSTALLER_PATH}", 0)
$view = $database.OpenView("SELECT Value FROM Property WHERE Property = 'ProductCode'")
$null = $view.Execute()
$productCode = $view.Fetch().StringData(1)
$null = $view.Close()
$null = [System.Runtime.InteropServices.Marshal]::ReleaseComObject($view)
$null = [System.Runtime.InteropServices.Marshal]::ReleaseComObject($database)

$msiArgs = "/quiet /norestart /lv `"${logFile}`" /i `"${env:INSTALLER_PATH}`""

# The MSI only removes other versions the first time it's installed. If it's
# already installed, remove them here, then repair it: they share a folder. Repair
# even if there are none, in case an earlier run failed after removing them.
$installed = @($installer.RelatedProducts($upgradeCode))
if ($installed -contains $productCode) {
  foreach ($otherCode in ($installed | Where-Object { $_ -ne $productCode })) {
    Write-Host "Removing CrisisGo $($installer.ProductInfo($otherCode, 'VersionString')) ($otherCode)"
    $removeProcess = Start-Process msiexec.exe `
      -ArgumentList "/quiet /norestart /x $otherCode" `
      -PassThru -Wait
    if ($successCodes -notcontains $removeProcess.ExitCode) {
      Write-Host "Removal exited $($removeProcess.ExitCode)"
      Exit $removeProcess.ExitCode
    }
  }
  $msiArgs += " REINSTALL=ALL REINSTALLMODE=amus"
}

$installProcess = Start-Process msiexec.exe -ArgumentList $msiArgs -PassThru -Verb RunAs -Wait

Get-Content $logFile -Tail 500

if ($successCodes -contains $installProcess.ExitCode) {
  Exit 0
}

Exit $installProcess.ExitCode

} catch {
  Write-Host "Error: $_"
  Exit 1
}
