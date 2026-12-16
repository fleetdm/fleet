# Paint.NET ships as a zip containing its MSI. The vendor's .exe installer
# hangs without installing anything when run as SYSTEM, so this uses the MSI build.

$zipFilePath = "${env:INSTALLER_PATH}"
$timeoutSeconds = 600

try {

# Extract into a new folder that only SYSTEM and Administrators can write to. Standard
# users can write to SYSTEM's %TEMP%, so an MSI extracted there could be swapped out.
$extractPath = Join-Path $env:ProgramData ("FleetPaintDotNetInstall-" + [guid]::NewGuid())
$acl = New-Object System.Security.AccessControl.DirectorySecurity
$acl.SetAccessRuleProtection($true, $false)
foreach ($sid in 'S-1-5-18', 'S-1-5-32-544') {
  $acl.AddAccessRule((New-Object System.Security.AccessControl.FileSystemAccessRule(
    (New-Object System.Security.Principal.SecurityIdentifier($sid)), 'FullControl',
    'ContainerInherit, ObjectInherit', 'None', 'Allow')))
}
$null = [System.IO.Directory]::CreateDirectory($extractPath, $acl)
Expand-Archive -Path $zipFilePath -DestinationPath $extractPath -Force

$msi = Get-ChildItem -Path $extractPath -Filter "*.msi" -Recurse -ErrorAction SilentlyContinue | Select-Object -First 1
if (-not $msi) {
  Write-Host "Error: MSI not found under $extractPath"
  Exit 1
}

# The MSI defaults to ALLUSERS=2; pin a per-machine install.
$logFile = Join-Path $extractPath "PaintDotNetInstall.log"
$process = Start-Process -FilePath "msiexec.exe" `
  -ArgumentList "/i `"$($msi.FullName)`" ALLUSERS=1 /quiet /norestart /l*v `"$logFile`"" `
  -PassThru
# Reading Handle now keeps ExitCode available after WaitForExit(timeout).
$null = $process.Handle
if ($process.WaitForExit($timeoutSeconds * 1000)) {
  $exitCode = $process.ExitCode
} else {
  Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
  Write-Host "Timed out after $timeoutSeconds seconds waiting for the installer."
  $exitCode = 1460  # ERROR_TIMEOUT
}
Write-Host "Install exit code (msiexec): $exitCode"
if ($exitCode -notin 0, 3010, 1641) {
  Get-Content $logFile -Tail 50 -ErrorAction SilentlyContinue
}

Remove-Item -Path $extractPath -Recurse -Force -ErrorAction SilentlyContinue

# 3010 = success, reboot required; 1641 = success, reboot initiated.
if ($exitCode -eq 3010 -or $exitCode -eq 1641) { Exit 0 }

Exit $exitCode

} catch {
  Write-Host "Error: $_"
  Exit 1
}
