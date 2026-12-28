# Removes JetBrains dotTrace via its registry uninstall entries. dotTrace registers
# one entry for the standalone profiler and one per Visual Studio instance it is
# integrated into, so every match is removed. Running profiler and Visual Studio
# processes are stopped first. The JetBrains uninstaller takes /Silent=True, not /S.
#
# dotTrace also installs the JetBrains ETW Host Service, which its uninstaller
# leaves behind. Other JetBrains tools share it, so it is removed only when no
# other JetBrains product remains installed.

$softwareNameLike = "JetBrains dotTrace*"
$publisherLike = "*JetBrains*"
$etwHostNameLike = "JetBrains ETW Host Service*"

$paths = @(
  'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall',
  'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall'
)

function Get-UninstallEntries([switch]$IncludeUsers) {
    $roots = [System.Collections.Generic.List[string]]::new()
    $paths | ForEach-Object { $roots.Add($_) }
    if ($IncludeUsers) {
        # Per-user JetBrains installs (such as ReSharper) also use the ETW Host Service.
        foreach ($hive in (Get-ChildItem 'Registry::HKEY_USERS' -ErrorAction SilentlyContinue)) {
            if ($hive.PSChildName -notmatch '^S-1-(5-21|12-1)-[\d-]+$') { continue }
            $roots.Add("Registry::$($hive.Name)\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall")
        }
    }
    Get-ChildItem -Path $roots -ErrorAction SilentlyContinue |
        ForEach-Object { Get-ItemProperty $_.PSPath -ErrorAction SilentlyContinue } |
        Where-Object { $_.DisplayName }
}

function Get-DotTraceEntries {
    @(Get-UninstallEntries | Where-Object {
        $_.DisplayName -like $softwareNameLike -and
        $_.Publisher -like $publisherLike
    })
}

$exitCode = 0

try {

[array]$selected = Get-DotTraceEntries | Where-Object { $_.UninstallString }

if ($selected.Count -eq 0) {
    Write-Host "Uninstall entry not found for $softwareNameLike."
} else {
    Get-Service -Name 'JetBrainsETW*' -ErrorAction SilentlyContinue | Stop-Service -Force -ErrorAction SilentlyContinue
    Stop-Process -Name "dotTrace*" -Force -ErrorAction SilentlyContinue
    Stop-Process -Name "JetBrains.dotTrace.*" -Force -ErrorAction SilentlyContinue
    Stop-Process -Name "JetBrains.Etw.Collector.Host" -Force -ErrorAction SilentlyContinue
    Stop-Process -Name "JetBrains.Platform.Satellite" -Force -ErrorAction SilentlyContinue
    Stop-Process -Name "devenv" -Force -ErrorAction SilentlyContinue
}

foreach ($entry in $selected) {
    $uninstallCommand = $entry.UninstallString

    # JetBrains stores unquoted paths that contain spaces.
    $exePath = ""
    $existingArgs = ""
    if ($uninstallCommand -match '^\s*"([^"]+)"\s*(.*)$') {
        $exePath = $matches[1]
        $existingArgs = $matches[2].Trim()
    } elseif ($uninstallCommand -match '(?i)^\s*(.+?\.exe)\s*(.*)$') {
        $exePath = $matches[1]
        $existingArgs = $matches[2].Trim()
    } elseif ($uninstallCommand -match '^\s*(\S+)\s*(.*)$') {
        $exePath = $matches[1]
        $existingArgs = $matches[2].Trim()
    } else {
        Write-Host "Could not parse uninstall string: $uninstallCommand"
        $exitCode = 1
        continue
    }

    if ($existingArgs -notmatch '(?i)/Silent=') {
        $existingArgs = ("$existingArgs /Silent=True").Trim()
    }

    Write-Host "Selected entry DisplayName: $($entry.DisplayName)"
    Write-Host "Uninstall command: $exePath"
    Write-Host "Uninstall args: $existingArgs"

    $processOptions = @{
        FilePath = $exePath
        PassThru = $true
        Wait = $true
    }

    if ($existingArgs -ne '') {
        $processOptions.ArgumentList = $existingArgs
    }

    $process = Start-Process @processOptions
    Write-Host "Uninstall exit code: $($process.ExitCode)"
    if (@(0, 1641, 3010) -notcontains $process.ExitCode) {
        $exitCode = $process.ExitCode
    }
}

if ($exitCode -ne 0) {
    Exit $exitCode
}

$deadline = (Get-Date).AddSeconds(300)
while ((Get-DotTraceEntries).Count -gt 0 -and (Get-Date) -lt $deadline) {
    Start-Sleep -Seconds 5
}

[array]$remaining = Get-UninstallEntries -IncludeUsers
[array]$etwHosts = $remaining | Where-Object {
    $_.DisplayName -like $etwHostNameLike -and $_.PSPath -like '*HKEY_LOCAL_MACHINE*'
}
[array]$otherJetBrains = $remaining | Where-Object {
    $_.DisplayName -notlike $etwHostNameLike -and
    ($_.Publisher -like $publisherLike -or $_.DisplayName -like 'JetBrains *')
}

if ($etwHosts.Count -gt 0 -and $otherJetBrains.Count -gt 0) {
    Write-Host "Keeping the JetBrains ETW Host Service for: $(($otherJetBrains.DisplayName | Sort-Object -Unique) -join ', ')"
    Exit 0
}

foreach ($etwHost in $etwHosts) {
    $productCode = $null
    if ($etwHost.PSChildName -match '^\{[0-9A-Fa-f-]{36}\}$') {
        $productCode = $etwHost.PSChildName
    } elseif ($etwHost.UninstallString -match '\{[0-9A-Fa-f-]{36}\}') {
        $productCode = $matches[0]
    }
    if (-not $productCode) {
        Write-Host "No MSI product code for $($etwHost.DisplayName): $($etwHost.UninstallString)"
        $exitCode = 1
        continue
    }

    Write-Host "Removing $($etwHost.DisplayName) $($etwHost.DisplayVersion) ($productCode)"
    $process = Start-Process -FilePath "msiexec.exe" -ArgumentList "/x $productCode /qn /norestart" -PassThru -Wait
    Write-Host "ETW Host Service uninstall exit code: $($process.ExitCode)"
    # 1605: already removed. 1641/3010: reboot initiated/required.
    if (@(0, 1605, 1641, 3010) -notcontains $process.ExitCode) {
        $exitCode = $process.ExitCode
    }
}

Exit $exitCode

} catch {
    Write-Host "Error: $_"
    Exit 1
}
