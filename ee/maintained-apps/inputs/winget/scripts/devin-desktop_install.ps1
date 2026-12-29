# Learn more about .exe install scripts:
# http://fleetdm.com/learn-more-about/exe-install-scripts

$exeFilePath = "${env:INSTALLER_PATH}"

try {

# Devin Desktop replaces a machine-wide Windsurf install in place. Setup can't
# replace files that are in use, so every process running from the install
# folder is stopped first. Unsaved changes are lost.
$installDir = Join-Path $env:ProgramFiles "Devin"
$entry = Get-ItemProperty -Path @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*',
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'
) -ErrorAction SilentlyContinue |
    Where-Object { $_.DisplayName -in @("Devin", "Windsurf") -and $_.Publisher -eq "Codeium" -and $_.InstallLocation } |
    Select-Object -First 1
if ($entry) { $installDir = "$($entry.InstallLocation)".TrimEnd('\') }

$running = @(Get-Process -ErrorAction SilentlyContinue |
    Where-Object { $_.Path -and $_.Path.StartsWith("$installDir\", [System.StringComparison]::OrdinalIgnoreCase) })
foreach ($proc in $running) {
    Write-Host "Stopping $($proc.Name) (PID $($proc.Id)) before installing."
    Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
}
$running | Wait-Process -Timeout 30 -ErrorAction SilentlyContinue

# Inno Setup installer. /MERGETASKS=!runcode keeps Setup from launching
# Devin Desktop when it finishes.
function Invoke-Setup {
    $process = Start-Process -FilePath "$exeFilePath" -PassThru `
        -ArgumentList "/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /MERGETASKS=!runcode"
    # Reading the handle keeps ExitCode available after the process exits.
    $null = $process.Handle
    $process.WaitForExit()
    return $process.ExitCode
}

$exitCode = Invoke-Setup

# A file can stay locked for a moment after the app is stopped. Setup rolls
# back cleanly on exit code 5, so retry once.
if ($exitCode -eq 5 -and $running) {
    Write-Host "Install exit code: 5. Retrying in 10 seconds."
    Start-Sleep -Seconds 10
    $exitCode = Invoke-Setup
}

Write-Host "Install exit code: $exitCode"
# 3010 and 1641 mean a reboot is needed to finish; the install succeeded.
if (@(0, 3010, 1641) -contains $exitCode) { Exit 0 }
Exit $exitCode

} catch {
  Write-Host "Error: $_"
  Exit 1
}
