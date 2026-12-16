# Removes the 1Password CLI that Fleet installed: its Program Files folder, its system
# PATH entry, and its registry entry. A copy installed another way (for example, with
# winget) is left alone.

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

function Remove-MachinePath($dir) {
    $key = [Microsoft.Win32.Registry]::LocalMachine.OpenSubKey($environmentKey, $true)
    try {
        if ($key.GetValueNames() -notcontains 'Path') { return }
        $current = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
        $kept = @($current -split ';' | Where-Object {
                [Environment]::ExpandEnvironmentVariables($_).Trim().TrimEnd('\') -ine $dir
            })
        $updated = $kept -join ';'
        if ($updated -ne $current) { $key.SetValue('Path', $updated, $key.GetValueKind('Path')) }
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
    if (Test-Path -LiteralPath $installDir) { Move-Folder $installDir $removedDir }

    Remove-MachinePath $installDir
    if (Test-Path -LiteralPath $uninstallKey) { Remove-Item -LiteralPath $uninstallKey -Recurse -Force -ErrorAction Stop }
    try { Remove-Folder $removedDir } catch { Write-Host "Warning: $_" }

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
