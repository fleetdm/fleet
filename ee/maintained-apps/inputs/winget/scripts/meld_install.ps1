# Learn more about .exe install scripts:
# http://fleetdm.com/learn-more-about/exe-install-scripts
#
# Meld ships as an NSIS installer. /AllUsers picks its per-machine mode.

$exeFilePath = "${env:INSTALLER_PATH}"

$displayNameLike = "Meld"
$publisher = "Meld Project"
$installDir = "${env:ProgramFiles}\Meld\"
$installArgs = '/S /AllUsers'

$installTimeoutSeconds = 600
$registrationTimeoutSeconds = 60

$uninstallKeys = @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*',
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'
)

function Get-AppEntries {
    Get-ItemProperty -Path $uninstallKeys -ErrorAction SilentlyContinue |
        Where-Object { $_.DisplayName -like $displayNameLike -and $_.Publisher -like "$publisher*" }
}

function Get-AppEntry { Get-AppEntries | Select-Object -First 1 }

function Get-NewEntries {
    Get-AppEntries | Where-Object { $_.DisplayVersion -and $previousVersions -notcontains $_.DisplayVersion }
}

# Meld 3.24.0 registered in the 32-bit registry view and 3.24.1 moved to the
# 64-bit one, so updating leaves the old version listed. Both entries point to
# the same uninstaller.
function Remove-StaleEntries {
    $entries = @(Get-AppEntries)
    $current = $entries |
        Sort-Object { $previousEntries -notcontains "$($_.PSPath)|$($_.DisplayVersion)" }, { [version]$_.DisplayVersion } -Descending |
        Select-Object -First 1
    $entries |
        Where-Object { $_.PSPath -ne $current.PSPath -and $_.UninstallString -eq $current.UninstallString } |
        ForEach-Object {
            Write-Host "Removing the leftover entry for version $($_.DisplayVersion)."
            Remove-Item -Path $_.PSPath -Recurse -Force -ErrorAction Stop
        }
}

try {
    if (-not (Test-Path $exeFilePath)) {
        Write-Host "Error: Installer file not found at: $exeFilePath"
        Exit 1
    }

    # Setup can't replace files a running copy holds, and can't close another
    # user's session from SYSTEM, so stop the app first.
    Get-Process -ErrorAction SilentlyContinue |
        Where-Object { $_.Path -and $_.Path -like "$installDir*" } |
        Stop-Process -Force -ErrorAction SilentlyContinue

    # A stopped installer must not pass on a version that was already installed.
    $previousVersions = @(Get-AppEntries | ForEach-Object { $_.DisplayVersion })
    $previousEntries = @(Get-AppEntries | ForEach-Object { "$($_.PSPath)|$($_.DisplayVersion)" })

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
        Write-Host "Meld did not register in Add/Remove Programs."
        Exit 1
    }
    Write-Host "Registered '$($entry.DisplayName)', version $($entry.DisplayVersion)."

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
        Remove-StaleEntries
        Exit 0
    }

    # 3010 (reboot required) and 1641 (reboot initiated) are successful installs.
    if ($exitCode -notin @(0, 3010, 1641)) { Exit $exitCode }

    Remove-StaleEntries
    Exit 0

} catch {
    Write-Host "Error: $_"
    Exit 1
}
