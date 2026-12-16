# Removes the 1Password CLI that Fleet installed: its Program Files folder, its system
# PATH entry, and its registry entry. A copy installed another way (for example, with
# winget) is left alone. If something can't be removed, the script fails and can be run again.

$installDir = Join-Path $env:ProgramFiles '1Password CLI'
$uninstallKey = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Fleet.AgileBits.1Password.CLI'
$environmentKey = 'SYSTEM\CurrentControlSet\Control\Session Manager\Environment'

$removedDir = "$installDir.old"

function Remove-Folder($path) {
    for ($attempt = 0; $attempt -lt 10 -and (Test-Path -LiteralPath $path); $attempt++) {
        Remove-Item -LiteralPath $path -Recurse -Force -ErrorAction SilentlyContinue
        if (Test-Path -LiteralPath $path) { Start-Sleep -Seconds 1 }
    }
    if (Test-Path -LiteralPath $path) { throw "Couldn't remove $path. A file in it may be in use." }
}

function Move-Folder($from, $to) {
    for ($attempt = 0; $attempt -lt 10; $attempt++) {
        try {
            [IO.Directory]::Move($from, $to)
            return
        } catch {
            $lastError = $_.Exception.Message
            Start-Sleep -Seconds 1
        }
    }
    throw "Couldn't move $from to ${to}: $lastError"
}

# Adds $dir to the system PATH, or removes it. Returns $true if PATH changed.
function Set-MachinePathEntry($dir, [bool]$present) {
    $key = [Microsoft.Win32.Registry]::LocalMachine.OpenSubKey($environmentKey, $true)
    if (-not $key) { throw "Couldn't open the system environment settings." }
    try {
        $current = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
        $kind = [Microsoft.Win32.RegistryValueKind]::ExpandString
        if ($key.GetValueNames() -contains 'Path') { $kind = $key.GetValueKind('Path') }
        $entries = @($current -split ';')
        $others = @($entries | Where-Object {
                [Environment]::ExpandEnvironmentVariables($_).Trim().TrimEnd('\') -ine $dir
            })
        if ($present -eq ($others.Count -ne $entries.Count)) { return $false }
        if ($present) {
            $updated = (@($current.TrimEnd(';'), $dir) | Where-Object { $_ }) -join ';'
        } else {
            $updated = $others -join ';'
        }
        $key.SetValue('Path', $updated, $kind)
        return $true
    } finally {
        $key.Close()
    }
}

try {
    $wasInstalled = (Test-Path -LiteralPath $installDir) -or (Test-Path -LiteralPath $uninstallKey)

    $running = @(Get-Process -ErrorAction SilentlyContinue |
        Where-Object { $_.Path -and $_.Path.StartsWith("$installDir\", [StringComparison]::OrdinalIgnoreCase) })
    if ($running.Count -gt 0) {
        Write-Host "Stopping $($running.Count) running process(es) in $installDir."
        $running | Stop-Process -Force -ErrorAction SilentlyContinue
        $running | Wait-Process -Timeout 30 -ErrorAction SilentlyContinue
    }

    Remove-Folder "$installDir.new"
    Remove-Folder $removedDir
    # Renaming the folder fails if any file in it is in use, before anything is deleted.
    $moved = Test-Path -LiteralPath $installDir
    if ($moved) { Move-Folder $installDir $removedDir }
    try {
        if (Test-Path -LiteralPath $uninstallKey) { Remove-Item -LiteralPath $uninstallKey -Recurse -Force -ErrorAction Stop }
    } catch {
        $failure = $_
        # Fleet still detects the app, so put its files back.
        if ($moved) { try { Move-Folder $removedDir $installDir } catch { Write-Host "Warning: $_" } }
        throw $failure
    }

    $leftovers = @()
    try { Set-MachinePathEntry $installDir $false | Out-Null } catch { $leftovers += "$_" }
    try { Remove-Folder $removedDir } catch { $leftovers += "$_" }
    if ($leftovers.Count -gt 0) { throw ($leftovers -join ' ') }

    if ($wasInstalled) {
        Write-Host "Removed 1Password CLI from $installDir."
    } else {
        Write-Host "1Password CLI wasn't installed in $installDir."
    }
    Exit 0
} catch {
    Write-Host "Error: $_"
    Exit 1
}
