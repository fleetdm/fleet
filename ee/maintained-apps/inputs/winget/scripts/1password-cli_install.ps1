# Installs 1Password CLI for all users. It ships as a zip with no installer, so this
# script extracts it to Program Files, adds that folder to the system PATH, and adds the
# registry entry that Fleet reads to detect the app and its version. If a step fails, it
# puts back what was there before. Programs that are already running keep their old PATH.

$zipPath = "${env:INSTALLER_PATH}"
$version = $PACKAGE_VERSION

$displayName = '1Password CLI'
$publisher = 'AgileBits'
$mainExe = 'op.exe'
$installDir = Join-Path $env:ProgramFiles '1Password CLI'
$uninstallKey = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Fleet.AgileBits.1Password.CLI'
$environmentKey = 'SYSTEM\CurrentControlSet\Control\Session Manager\Environment'

$stagingDir = "$installDir.new"
$previousDir = "$installDir.old"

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

function Register-App($registeredVersion) {
    if (-not (Test-Path -LiteralPath $uninstallKey)) {
        New-Item -Path $uninstallKey -Force -ErrorAction Stop | Out-Null
    }
    $values = @{
        DisplayName     = $displayName
        DisplayVersion  = $registeredVersion
        Publisher       = $publisher
        InstallLocation = $installDir
        DisplayIcon     = Join-Path $installDir $mainExe
    }
    foreach ($value in $values.GetEnumerator()) {
        New-ItemProperty -LiteralPath $uninstallKey -Name $value.Key -Value $value.Value -PropertyType String -Force -ErrorAction Stop | Out-Null
    }
    foreach ($name in 'NoModify', 'NoRepair') {
        New-ItemProperty -LiteralPath $uninstallKey -Name $name -Value 1 -PropertyType DWord -Force -ErrorAction Stop | Out-Null
    }
}

try {
    if (-not $version) { throw 'No version to register. Use the install script from the Fleet-maintained app.' }
    if (-not (Test-Path -LiteralPath $zipPath -PathType Leaf)) { throw "Installer not found: $zipPath" }

    Remove-Folder $stagingDir
    Remove-Folder $previousDir
    New-Item -ItemType Directory -Path $stagingDir -Force -ErrorAction Stop | Out-Null
    Expand-Archive -LiteralPath $zipPath -DestinationPath $stagingDir -Force -ErrorAction Stop
    if (-not (Test-Path -LiteralPath (Join-Path $stagingDir $mainExe) -PathType Leaf)) {
        throw "$mainExe wasn't found in $zipPath."
    }

    $running = @(Get-Process -ErrorAction SilentlyContinue |
        Where-Object { $_.Path -and $_.Path.StartsWith("$installDir\", [StringComparison]::OrdinalIgnoreCase) })
    if ($running.Count -gt 0) {
        Write-Host "Stopping $($running.Count) running process(es) in $installDir."
        $running | Stop-Process -Force -ErrorAction SilentlyContinue
        $running | Wait-Process -Timeout 30 -ErrorAction SilentlyContinue
    }

    $previousVersion = (Get-ItemProperty -LiteralPath $uninstallKey -ErrorAction SilentlyContinue).DisplayVersion
    $hadPrevious = Test-Path -LiteralPath $installDir
    $pathAdded = $false
    if ($hadPrevious) { Move-Folder $installDir $previousDir }
    try {
        Move-Folder $stagingDir $installDir
        $pathAdded = Set-MachinePathEntry $installDir $true
        Register-App $version
    } catch {
        $failure = $_
        try {
            Remove-Folder $installDir
            if ($hadPrevious) { Move-Folder $previousDir $installDir }
            if ($pathAdded) { Set-MachinePathEntry $installDir $false | Out-Null }
            if ($previousVersion) {
                Register-App $previousVersion
            } elseif (Test-Path -LiteralPath $uninstallKey) {
                Remove-Item -LiteralPath $uninstallKey -Recurse -Force -ErrorAction Stop
            }
        } catch {
            Write-Host "Warning: couldn't put back what was there before: $_"
        }
        throw $failure
    }
    try { Remove-Folder $previousDir } catch { Write-Host "Warning: $_" }

    Write-Host "Installed $displayName $version to $installDir."
    Exit 0
} catch {
    Write-Host "Error: $_"
    Exit 1
} finally {
    Remove-Item -LiteralPath $stagingDir -Recurse -Force -ErrorAction SilentlyContinue
}
