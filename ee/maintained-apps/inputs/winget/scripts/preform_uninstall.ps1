# Uninstall PreForm (WiX burn bundle).
# Burn bundles register the bundle's own ARP entry (UninstallString = the cached
# setup.exe, run with /uninstall /quiet /norestart) alongside MSI *component*
# entries. Prefer the bundle (a .exe UninstallString) over any MsiExec component;
# shelling MsiExec.exe with /uninstall fails (exit 1619), and /I{GUID} would
# install/repair rather than uninstall.

$softwareNameLike = "*PreForm*"

$paths = @(
  'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall',
  'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall',
  'HKCU:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall',
  'HKCU:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall'
)

$exitCode = 0

try {

[array]$uninstallKeys = Get-ChildItem -Path $paths -ErrorAction SilentlyContinue |
    ForEach-Object { Get-ItemProperty $_.PSPath }

[array]$matchedKeys = $uninstallKeys | Where-Object { $_.DisplayName -like $softwareNameLike }

# Prefer the burn bundle (.exe UninstallString, not MsiExec.exe) over MSI components.
$bundleKeys = @($matchedKeys | Where-Object {
    $u = $_.QuietUninstallString
    if ([string]::IsNullOrWhiteSpace($u)) { $u = $_.UninstallString }
    $u -match '(?i)\.exe' -and $u -notmatch '(?i)^\s*"?\s*MsiExec\.exe'
})
if ($bundleKeys.Count -gt 0) {
    $orderedKeys = @($bundleKeys) + @($matchedKeys | Where-Object { $bundleKeys -notcontains $_ })
} else {
    $orderedKeys = $matchedKeys
}

$foundUninstaller = $false
foreach ($key in $orderedKeys) {
    $foundUninstaller = $true
    $uninstallCommand = if ($key.QuietUninstallString) { $key.QuietUninstallString } else { $key.UninstallString }
    if ([string]::IsNullOrWhiteSpace($uninstallCommand)) { continue }

    # Parse defensively: quoted path, unquoted path-with-spaces, or bare token.
    $exe = $null; $existingArgs = ""
    if ($uninstallCommand -match '^\s*"([^"]+)"\s*(.*)$') { $exe = $matches[1]; $existingArgs = $matches[2].Trim() }
    elseif ($uninstallCommand -match '(?i)^\s*(.+?\.exe)\s*(.*)$') { $exe = $matches[1]; $existingArgs = $matches[2].Trim() }
    elseif ($uninstallCommand -match '^\s*(\S+)\s*(.*)$') { $exe = $matches[1]; $existingArgs = $matches[2].Trim() }
    else { Write-Host "Error: Could not parse uninstall command: $uninstallCommand"; Exit 1 }

    if ($exe -match '(?i)MsiExec\.exe$') {
        # MSI component fallback: rewrite /I{GUID} -> /X{GUID} so we uninstall.
        $uninstallArgs = $existingArgs -replace '(?i)/I({)', '/X$1'
        if ($uninstallArgs -notmatch '(?i)/quiet|/qn') { $uninstallArgs = "$uninstallArgs /quiet".Trim() }
        if ($uninstallArgs -notmatch '(?i)/norestart') { $uninstallArgs = "$uninstallArgs /norestart".Trim() }
    } else {
        # Burn bundle setup.exe: uninstall silently.
        $uninstallArgs = $existingArgs
        if ($uninstallArgs -notmatch '(?i)/uninstall') { $uninstallArgs = "$uninstallArgs /uninstall".Trim() }
        if ($uninstallArgs -notmatch '(?i)/quiet|/silent') { $uninstallArgs = "$uninstallArgs /quiet".Trim() }
        if ($uninstallArgs -notmatch '(?i)/norestart') { $uninstallArgs = "$uninstallArgs /norestart".Trim() }
    }

    Write-Host "Uninstall command: $exe"
    Write-Host "Uninstall args: $uninstallArgs"

    $processOptions = @{ FilePath = $exe; PassThru = $true; Wait = $true }
    if ($uninstallArgs -ne '') { $processOptions.ArgumentList = $uninstallArgs }
    $process = Start-Process @processOptions
    $exitCode = $process.ExitCode
    Write-Host "Uninstall exit code: $exitCode"
    break
}

if (-not $foundUninstaller) { Write-Host "Uninstall entry not found for $softwareNameLike" }
if (@(0, 3010, 1641) -notcontains $exitCode) { Exit $exitCode }

} catch {
    Write-Host "Error: $_"
    Exit 1
}

# The bundle also installs the Formlabs updater (an Omaha fork) with
# RuntimeMode=1, which stops it from ever uninstalling itself, and its MSI
# leaves it in place. Remove it once no other Formlabs product uses it.
$updateKey = 'HKLM:\SOFTWARE\WOW6432Node\Formlabs\Update'
$updaterAppId = '{0DE436A5-706A-4B1D-AB9B-27B607C90677}'
$updateDir = Join-Path ${env:ProgramFiles(x86)} 'Formlabs\Update'

$otherClients = @(Get-ChildItem "$updateKey\Clients" -ErrorAction SilentlyContinue |
    Where-Object { $_.PSChildName -ne $updaterAppId })
$arpRoots = @(
  'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall',
  'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall'
)
Get-ChildItem Registry::HKEY_USERS -ErrorAction SilentlyContinue | ForEach-Object {
    $arpRoots += "Registry::$($_.Name)\Software\Microsoft\Windows\CurrentVersion\Uninstall"
}
$otherProducts = @(Get-ChildItem -Path $arpRoots -ErrorAction SilentlyContinue |
    ForEach-Object { Get-ItemProperty $_.PSPath -ErrorAction SilentlyContinue } |
    Where-Object { $_.Publisher -like 'Formlabs*' -and $_.DisplayName })
if ($otherClients.Count -or $otherProducts.Count) {
    Write-Host "Other Formlabs software is installed; leaving the Formlabs updater in place."
    Exit $exitCode
}

$uninstallCmd = (Get-ItemProperty $updateKey -ErrorAction SilentlyContinue).UninstallCmdLine
if ($uninstallCmd -match '^\s*"([^"]+)"\s*(.*)$' -and (Test-Path -LiteralPath $matches[1])) {
    $updaterExe = $matches[1]; $updaterArgs = $matches[2].Trim()
    Remove-ItemProperty $updateKey -Name RuntimeMode -ErrorAction SilentlyContinue
    Write-Host "Removing the Formlabs updater: $updaterExe $updaterArgs"
    $process = Start-Process -FilePath $updaterExe -ArgumentList $updaterArgs -PassThru
    if (-not $process.WaitForExit(300 * 1000)) {
        Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
        Write-Host "The Formlabs updater's uninstaller timed out."
    }
}

# Fallback for anything its uninstaller left behind.
$updaterServices = @('formlabs', 'formlabsm' | Where-Object {
    (Get-ItemProperty "HKLM:\SYSTEM\CurrentControlSet\Services\$_" -ErrorAction SilentlyContinue).ImagePath -like '*\Formlabs\Update\FormlabsUpdate.exe*'
})
foreach ($name in $updaterServices) {
    Write-Host "Deleting the $name service."
    & sc.exe stop $name 2>&1 | Out-Null
    & sc.exe delete $name 2>&1 | Out-Null
}
Get-ScheduledTask -TaskName 'FormlabsUpdateTaskMachine*' -ErrorAction SilentlyContinue | ForEach-Object {
    Write-Host "Deleting scheduled task $($_.TaskName)."
    Unregister-ScheduledTask -TaskName $_.TaskName -TaskPath $_.TaskPath -Confirm:$false -ErrorAction SilentlyContinue
}
Get-Process -ErrorAction SilentlyContinue | Where-Object { $_.Path -like "$updateDir\*" } |
    Stop-Process -Force -ErrorAction SilentlyContinue
for ($i = 0; $i -lt 10 -and (Test-Path -LiteralPath $updateDir); $i++) {
    Remove-Item -LiteralPath $updateDir -Recurse -Force -ErrorAction SilentlyContinue
    if (Test-Path -LiteralPath $updateDir) { Start-Sleep -Seconds 1 }
}
Remove-Item -LiteralPath $updateKey -Recurse -Force -ErrorAction SilentlyContinue
$formlabsDir = Split-Path $updateDir
foreach ($dir in 'CrashReports', 'Temp') {
    Remove-Item -LiteralPath (Join-Path $formlabsDir $dir) -Recurse -Force -ErrorAction SilentlyContinue
}
foreach ($path in $formlabsDir, 'HKLM:\SOFTWARE\WOW6432Node\Formlabs') {
    if ((Test-Path -LiteralPath $path) -and -not (Get-ChildItem -LiteralPath $path -Force -ErrorAction SilentlyContinue)) {
        Remove-Item -LiteralPath $path -Force -ErrorAction SilentlyContinue
    }
}

$serviceLeft = @($updaterServices | Where-Object {
    $key = "HKLM:\SYSTEM\CurrentControlSet\Services\$_"
    (Test-Path $key) -and -not (Get-ItemProperty $key -Name DeleteFlag -ErrorAction SilentlyContinue)
})
if ($serviceLeft.Count -or (Test-Path -LiteralPath (Join-Path $updateDir 'FormlabsUpdate.exe'))) {
    Write-Host "Error: the Formlabs updater is still installed."
    Exit 1
}
Exit $exitCode
