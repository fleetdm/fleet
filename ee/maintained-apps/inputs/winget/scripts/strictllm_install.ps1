$ErrorActionPreference = 'Stop'

# Install for all users when setup runs under SYSTEM.
$process = Start-Process -FilePath $env:INSTALLER_PATH -ArgumentList '/S', '/allusers' -Wait -PassThru
if ($process.ExitCode -in @(0, 3010, 1641)) { exit 0 }
exit $process.ExitCode
