# Dell Optimizer is an InstallShield Suite setup. Its uninstall entry runs the
# cached setup with "-remove -runfromtemp"; -silent suppresses the UI. Its
# inner MSIs register hidden entries with the same name but publisher "Dell",
# so match the publisher too. Dell Core Services, the .NET and VC++ runtimes
# it installs are shared and stay installed.

$softwareName = "Dell Optimizer"
$publisher = "Dell Technologies Inc."
$expectedExitCodes = @(0, 1641, 3010)

function Get-InstalledEntry {
    $paths = @(
        'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*',
        'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'
    )
    Get-ItemProperty -Path $paths -ErrorAction SilentlyContinue |
        Where-Object { $_.DisplayName -eq $softwareName -and $_.Publisher -eq $publisher } |
        Select-Object -First 1
}

try {
    $entry = Get-InstalledEntry
    if (-not $entry) {
        Write-Host "$softwareName is not installed."
        Exit 0
    }

    $u = if ($entry.QuietUninstallString) { $entry.QuietUninstallString } else { $entry.UninstallString }
    if (-not $u) {
        Write-Host "No uninstall command registered for $softwareName."
        Exit 1
    }

    if ($u -match '^\s*"([^"]+)"\s*(.*)$') {
        $exe = $Matches[1]; $uninstallArgs = $Matches[2].Trim()
    } elseif ($u -match '(?i)^\s*(.+?\.exe)\s*(.*)$') {
        $exe = $Matches[1]; $uninstallArgs = $Matches[2].Trim()
    } elseif ($u -match '^\s*(\S+)\s*(.*)$') {
        $exe = $Matches[1]; $uninstallArgs = $Matches[2].Trim()
    } else {
        Write-Host "Could not parse uninstall command: $u"
        Exit 1
    }

    if ($exe -match '(?i)msiexec') {
        $code = $entry.PSChildName
        if ($code -notmatch '^\{[0-9A-Fa-f-]+\}$' -and $uninstallArgs -match '(\{[0-9A-Fa-f-]+\})') { $code = $Matches[1] }
        $exe = "msiexec.exe"
        $uninstallArgs = "/x $code /qn /norestart"
    } else {
        if ($uninstallArgs -notmatch '(?i)(^|\s)[-/]remove(\s|$)') { $uninstallArgs = "$uninstallArgs -remove".Trim() }
        if ($uninstallArgs -notmatch '(?i)(^|\s)[-/]silent(\s|$)') { $uninstallArgs = "$uninstallArgs -silent".Trim() }
    }

    Stop-Process -Name "DellOptimizer.ThickClient" -Force -ErrorAction SilentlyContinue

    Write-Host "Uninstall command: `"$exe`" $uninstallArgs"
    $process = Start-Process -FilePath $exe -ArgumentList $uninstallArgs -PassThru -Wait
    $exitCode = $process.ExitCode
    Write-Host "Uninstall exit code: $exitCode"

    if ($expectedExitCodes -notcontains $exitCode) {
        if ($exitCode -gt [int]::MaxValue -or $exitCode -lt 0) { $exitCode = 1 }
        Exit $exitCode
    }

    # -runfromtemp relaunches the setup from %TEMP%, which can outlive the launcher.
    $sw = [Diagnostics.Stopwatch]::StartNew()
    while ((Get-InstalledEntry) -and $sw.Elapsed.TotalSeconds -lt 300) {
        Start-Sleep -Seconds 5
    }
    if (Get-InstalledEntry) {
        Write-Host "$softwareName is still registered after uninstall."
        Exit 1
    }

    Write-Host "$softwareName uninstalled."
    Exit 0
} catch {
    Write-Host "Error: $_"
    Exit 1
}
