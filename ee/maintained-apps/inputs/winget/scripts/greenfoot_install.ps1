# Learn more about install scripts:
# http://fleetdm.com/learn-more-about/install-scripts
#
# Greenfoot's MSI doesn't set ALLUSERS, so under Fleet its Start menu and desktop
# shortcuts land in the SYSTEM profile. ALLUSERS=1 puts them where every user sees them.

$logFile = "${env:TEMP}/fleet-install-software.log"

# 3010 = reboot required, 1641 = reboot initiated
$successCodes = @(0, 3010, 1641)

try {

$installProcess = Start-Process msiexec.exe `
  -ArgumentList "/quiet /norestart /lv `"${logFile}`" ALLUSERS=1 /i `"${env:INSTALLER_PATH}`"" `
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
