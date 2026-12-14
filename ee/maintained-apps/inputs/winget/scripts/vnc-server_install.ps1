# RealVNC Server ships as a zip of MSIs. Fleet downloads the zip to INSTALLER_PATH;
# this script extracts it and installs the x64 MSI per-machine and silently.
# The MSI sets ALLUSERS=1, so it always installs machine-wide.

$zipFilePath = "${env:INSTALLER_PATH}"

# MSI file names don't always state the architecture, so read the summary
# information Template property (PID 7), e.g. "x64;1033" or "Intel;1033".
function Get-MsiTemplate([string]$Path) {
    $installer = New-Object -ComObject WindowsInstaller.Installer
    $summary = $installer.GetType().InvokeMember("SummaryInformation", "GetProperty", $null, $installer, @($Path, 0))
    $summary.GetType().InvokeMember("Property", "GetProperty", $null, $summary, @(7))
}

try {
    $extractPath = Join-Path $env:TEMP "RealVNCServerInstall"

    if (Test-Path $extractPath) {
        Remove-Item -Path $extractPath -Recurse -Force
    }

    Expand-Archive -Path $zipFilePath -DestinationPath $extractPath -Force

    $msi = Get-ChildItem -Path $extractPath -Filter "*.msi" -Recurse -ErrorAction SilentlyContinue |
        Where-Object { (Get-MsiTemplate $_.FullName) -like "x64;*" } |
        Select-Object -First 1
    if (-not $msi) {
        Write-Host "Error: x64 MSI not found under $extractPath"
        Exit 1
    }

    $logFile = Join-Path $env:TEMP "RealVNCServerInstall.log"
    $process = Start-Process -FilePath "msiexec.exe" `
        -ArgumentList "/i `"$($msi.FullName)`" /quiet /norestart /l*v `"$logFile`"" `
        -PassThru -Wait
    $exitCode = $process.ExitCode
    Write-Host "Install exit code (msiexec): $exitCode"

    Remove-Item -Path $extractPath -Recurse -Force -ErrorAction SilentlyContinue

    # 3010 = success, reboot required; 1641 = success, reboot initiated.
    if ($exitCode -eq 3010 -or $exitCode -eq 1641) {
        Exit 0
    }

    Exit $exitCode

} catch {
    Write-Host "Error: $_"
    Exit 1
}
