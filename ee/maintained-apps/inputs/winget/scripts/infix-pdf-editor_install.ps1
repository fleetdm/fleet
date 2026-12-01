# Learn more about .exe install scripts:
# http://fleetdm.com/learn-more-about/exe-install-scripts
#
# Infix PDF Editor uses an Inno Setup installer; these switches run it silently machine-wide.
# Setup also installs the Infix PDF Printer, which leaves PrintDisp.exe running
# after Setup exits. Start-Process -Wait waits for that too and never returns, so
# wait for Setup itself.

$exeFilePath = "${env:INSTALLER_PATH}"
$timeoutSeconds = 1800

try {

$process = Start-Process -FilePath "$exeFilePath" `
  -ArgumentList "/VERYSILENT /SUPPRESSMSGBOXES /NORESTART" -PassThru
$null = $process.Handle  # keeps ExitCode readable after the process exits
if (-not $process.WaitForExit($timeoutSeconds * 1000)) {
  Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
  Write-Host "Setup did not finish within $timeoutSeconds seconds."
  Exit 1460  # ERROR_TIMEOUT
}
$exitCode = $process.ExitCode
Write-Host "Install exit code: $exitCode"

if ($exitCode -eq 3010 -or $exitCode -eq 1641) { Exit 0 }
Exit $exitCode

} catch {
  Write-Host "Error: $_"
  Exit 1
}
