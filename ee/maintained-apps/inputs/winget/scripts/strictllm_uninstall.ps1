$ErrorActionPreference = 'Stop'

$productCode = 'b97f3dde-3d3e-5c96-90a9-e425af909f62'
$uninstallSubkey = "Microsoft\Windows\CurrentVersion\Uninstall\$productCode"
$key = "HKLM:\SOFTWARE\$uninstallSubkey"

if (Test-Path -LiteralPath $key) {
    $command = (Get-ItemProperty -LiteralPath $key).UninstallString
    if ($command -match '^\s*"([^"]+\.exe)"(?:\s|$)' -or $command -match '^\s*([^"]+?\.exe)(?:\s|$)') {
        $uninstaller = $Matches[1]
    } else {
        throw 'The StrictLLM Chat uninstall registration has no valid executable path.'
    }

    $process = Start-Process -FilePath $uninstaller -ArgumentList '/S', '/allusers' -Wait -PassThru
    if ($process.ExitCode -notin @(0, 3010, 1641)) { exit $process.ExitCode }
    if (Test-Path -LiteralPath $key) { throw 'StrictLLM Chat is still registered after uninstall.' }
}

# Inventory also detects per-user copies in loaded hives. Their owners must uninstall them.
foreach ($hive in (Get-ChildItem -LiteralPath 'Registry::HKEY_USERS')) {
    if ($hive.Name -like '*_Classes') { continue }

    $userKey = "Registry::$($hive.Name)\SOFTWARE\$uninstallSubkey"
    $userKey32 = "Registry::$($hive.Name)\SOFTWARE\WOW6432Node\$uninstallSubkey"
    if ((Test-Path -LiteralPath $userKey) -or (Test-Path -LiteralPath $userKey32)) {
        throw 'A per-user StrictLLM Chat installation remains. Uninstall it from the account that installed it.'
    }
}
