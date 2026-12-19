# Learn more about install scripts:
# http://fleetdm.com/learn-more-about/install-scripts
#
# Podman CLI's MSI defaults to a per-user install (ALLUSERS=2, MSIINSTALLPERUSER=1).
# ALLUSERS=1 installs it for all users in Program Files.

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
