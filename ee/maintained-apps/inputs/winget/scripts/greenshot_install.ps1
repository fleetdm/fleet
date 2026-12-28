# Learn more about .exe install scripts:
# http://fleetdm.com/learn-more-about/exe-install-scripts
#
# Greenshot ships as an Inno Setup installer. /ALLUSERS picks its per-machine
# mode, which registers as "Greenshot <version>" in Add/Remove Programs.

$exeFilePath = "${env:INSTALLER_PATH}"

$displayNameLike = "Greenshot *"
$publisher = "Greenshot"
# 64-bit mode on x64 installs to Program Files; ARM64 gets Program Files (x86).
$installDirs = @("$env:ProgramFiles\Greenshot\", "${env:ProgramFiles(x86)}\Greenshot\")
$installArgs = '/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /SP- /ALLUSERS'

$installTimeoutSeconds = 600
$registrationTimeoutSeconds = 60

$uninstallKeys = @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*',
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'
)

function Test-InstallDirPath($path) {
    foreach ($dir in $installDirs) { if ($path -like "$dir*") { return $true } }
    return $false
}

function Get-AppEntries {
    Get-ItemProperty -Path $uninstallKeys -ErrorAction SilentlyContinue |
        Where-Object { $_.DisplayName -like $displayNameLike -and $_.Publisher -like "$publisher*" }
}

function Get-AppEntry { Get-AppEntries | Select-Object -First 1 }

function Get-NewEntries {
    Get-AppEntries | Where-Object { $_.DisplayVersion -and $previousVersions -notcontains $_.DisplayVersion }
}

try {
    if (-not (Test-Path $exeFilePath)) {
        Write-Host "Error: Installer file not found at: $exeFilePath"
        Exit 1
    }

    # Setup can't replace files a running copy holds, and can't close another
    # user's session from SYSTEM, so stop the app first.
    Get-Process -ErrorAction SilentlyContinue |
        Where-Object { $_.Path -and (Test-InstallDirPath $_.Path) } |
        Stop-Process -Force -ErrorAction SilentlyContinue

    # A stopped installer must not pass on a version that was already installed.
    $previousVersions = @(Get-AppEntries | ForEach-Object { $_.DisplayVersion })

    # Wait on the installer process alone; -Wait would also wait on children.
    $process = Start-Process -FilePath $exeFilePath -ArgumentList $installArgs -PassThru -NoNewWindow
    $null = $process.Handle

    $killed = $false
    if (-not $process.WaitForExit($installTimeoutSeconds * 1000)) {
        Write-Host "Installer did not exit within ${installTimeoutSeconds}s, stopping it."
        Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
        $null = $process.WaitForExit(30 * 1000)
        $killed = $true
    }

    $exitCode = $null
    if ($process.HasExited) {
        $exitCode = $process.ExitCode
        Write-Host "Install exit code: $exitCode"
    }

    # The installer can return before the Add/Remove Programs entry is written.
    $elapsed = 0
    while (-not (Get-AppEntry) -and ($elapsed -lt $registrationTimeoutSeconds)) {
        Start-Sleep -Seconds 5
        $elapsed += 5
    }

    $entry = Get-AppEntry
    if (-not $entry) {
        Write-Host "Greenshot did not register in Add/Remove Programs."
        Exit 1
    }
    Write-Host "Registered '$($entry.DisplayName)', version $($entry.DisplayVersion)."

    # Setup starts the app when it finishes. Under Fleet that copy runs hidden
    # as SYSTEM, where it keeps the app looking open, so stop it.
    Start-Sleep -Seconds 5
    Get-Process -ErrorAction SilentlyContinue |
        Where-Object { $_.Path -and (Test-InstallDirPath $_.Path) -and $_.SessionId -eq 0 } |
        Stop-Process -Force -ErrorAction SilentlyContinue

    if ($killed -or $null -eq $exitCode) {
        # On an upgrade the old entry already exists, so the wait above ends at once.
        $elapsed = 0
        while (-not (Get-NewEntries) -and ($elapsed -lt $registrationTimeoutSeconds)) {
            Start-Sleep -Seconds 5
            $elapsed += 5
        }
        if (-not (Get-NewEntries)) {
            Write-Host "Installer was stopped before it registered a new version."
            Exit 1
        }
        Exit 0
    }

    # 3010 (reboot required) and 1641 (reboot initiated) are successful installs.
    if ($exitCode -eq 3010 -or $exitCode -eq 1641) { Exit 0 }

    Exit $exitCode

} catch {
    Write-Host "Error: $_"
    Exit 1
}
