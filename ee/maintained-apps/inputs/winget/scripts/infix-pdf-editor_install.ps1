# Learn more about .exe install scripts:
# http://fleetdm.com/learn-more-about/exe-install-scripts
#
# Infix PDF Editor uses an Inno Setup installer; these switches run it silently machine-wide.
# Setup also installs the Infix PDF Printer, which leaves PrintDisp.exe running
# after Setup exits. Start-Process -Wait waits for that too and never returns, so
# wait for Setup itself.

$exeFilePath = "${env:INSTALLER_PATH}"
$timeoutSeconds = 1800

function Invoke-Setup {
  $process = Start-Process -FilePath "$exeFilePath" `
    -ArgumentList "/VERYSILENT /SUPPRESSMSGBOXES /NORESTART" -PassThru
  $null = $process.Handle  # keeps ExitCode readable after the process exits
  if (-not $process.WaitForExit($timeoutSeconds * 1000)) {
    Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
    Write-Host "Setup did not finish within $timeoutSeconds seconds."
    Exit 1460  # ERROR_TIMEOUT
  }
  return $process.ExitCode
}

try {

# Setup fails with exit code 5 when Infix PDF Editor is open. Fleet runs as
# SYSTEM, outside the user's session, so it can't ask the app to close: stop
# it first. Unsaved changes are lost.
$running = @(Get-Process -ErrorAction SilentlyContinue |
  Where-Object { $_.Path -like "*\Iceni\Infix*\*" })
foreach ($proc in $running) {
  Write-Host "Stopping $($proc.Name) (PID $($proc.Id)) before installing."
  Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
}
$running | Wait-Process -Timeout 30 -ErrorAction SilentlyContinue

$exitCode = Invoke-Setup

# A file can stay locked for a moment after the app is stopped. Setup rolls
# back cleanly on exit code 5, so retry once.
if ($exitCode -eq 5 -and $running) {
  Write-Host "Install exit code: 5. Retrying in 10 seconds."
  Start-Sleep -Seconds 10
  $exitCode = Invoke-Setup
}
Write-Host "Install exit code: $exitCode"

if ($exitCode -eq 3010 -or $exitCode -eq 1641) { Exit 0 }
Exit $exitCode

} catch {
  Write-Host "Error: $_"
  Exit 1
}
