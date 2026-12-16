$ErrorActionPreference = 'Stop'

# Look up the machine-wide registration using StrictLLM's stable product code.
$key = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\b97f3dde-3d3e-5c96-90a9-e425af909f62'
if (-not (Test-Path -LiteralPath $key)) { exit 0 }

$command = (Get-ItemProperty -LiteralPath $key).UninstallString
if ($command -match '^\s*"([^"]+\.exe)"(?:\s|$)' -or $command -match '^\s*([^"]+?\.exe)(?:\s|$)') {
    $uninstaller = $Matches[1]
} else {
    throw 'The StrictLLM Chat uninstall registration has no valid executable path.'
}

# Use the registered executable with the silent, machine-wide NSIS switches.
$process = Start-Process -FilePath $uninstaller -ArgumentList '/S', '/allusers' -Wait -PassThru
if ($process.ExitCode -notin @(0, 3010, 1641)) { exit $process.ExitCode }
if (Test-Path -LiteralPath $key) { throw 'StrictLLM Chat is still registered after uninstall.' }
