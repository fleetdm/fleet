# Learn more about install scripts:
# http://fleetdm.com/learn-more-about/install-scripts
#
# The Universal Forwarder MSI refuses a silent install unless AGREETOLICENSE=Yes.
# Configure the deployment server or receiving indexer afterward.

$logFile = "${env:TEMP}/fleet-install-software.log"

# 3010 = reboot required, 1641 = reboot initiated
$successCodes = @(0, 3010, 1641)

try {

$installProcess = Start-Process msiexec.exe `
  -ArgumentList "/quiet /norestart /lv `"${logFile}`" AGREETOLICENSE=Yes ALLUSERS=1 /i `"${env:INSTALLER_PATH}`"" `
  -PassThru -Verb RunAs -Wait -ErrorAction Stop

Get-Content $logFile -Tail 500

if ($successCodes -contains $installProcess.ExitCode) {
  Exit 0
}

Exit $installProcess.ExitCode

} catch {
  Write-Host "Error: $_"
  Exit 1
}
