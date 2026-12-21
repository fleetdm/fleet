# Learn more about install scripts:
# http://fleetdm.com/learn-more-about/install-scripts
#
# VeraCrypt's MSI refuses to install unless ACCEPTLICENSE=YES is passed.

$logFile = "${env:TEMP}/fleet-install-software.log"

# 3010 = reboot required, 1641 = reboot initiated
$successCodes = @(0, 3010, 1641)

try {

$installProcess = Start-Process msiexec.exe `
  -ArgumentList "/quiet /norestart /lv `"${logFile}`" ACCEPTLICENSE=YES /i `"${env:INSTALLER_PATH}`"" `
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
