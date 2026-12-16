# Runs Lightshot's Inno Setup uninstaller silently, then removes the Skillbrains
# Updater that Lightshot's installer adds, unless another Skillbrains product
# still uses it.

$displayNameLike = "Lightshot-*"
$publisher = "Skillbrains"
$installDir = "${env:ProgramFiles(x86)}\Skillbrains\lightshot\"
$uninstallArgs = '/VERYSILENT /SUPPRESSMSGBOXES /NORESTART'
# Shared by every wait below, and under Fleet's 5-minute script timeout so a hung
# uninstaller is still stopped and reported.
$removalTimeoutSeconds = 240
$updaterDir = "${env:ProgramFiles(x86)}\Skillbrains\Updater\"
$updaterKey = 'HKLM:\SOFTWARE\WOW6432Node\Skillbrains\Updater'

$uninstallKeys = @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*',
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'
)

function Get-AppEntry {
    Get-ItemProperty -Path $uninstallKeys -ErrorAction SilentlyContinue |
        Where-Object { $_.DisplayName -like $displayNameLike -and $_.Publisher -like "$publisher*" -and $_.UninstallString } |
        Sort-Object { $_.UninstallString -notmatch '(?i)msiexec' } |
        Select-Object -First 1
}

function Get-RemainingMs {
    [int][Math]::Max(0, ($removalTimeoutSeconds - $stopwatch.Elapsed.TotalSeconds) * 1000)
}

function Test-OtherSkillbrainsProduct {
    if (Get-ItemProperty -Path $uninstallKeys -ErrorAction SilentlyContinue |
            Where-Object { $_.Publisher -like "$publisher*" -and $_.DisplayName }) {
        return $true
    }
    # The Updater lists the products it updates, itself included.
    $productsFile = Join-Path $updaterDir 'MachineProducts.xml'
    if (-not (Test-Path -LiteralPath $productsFile)) { return $false }
    try {
        $names = @(([xml](Get-Content -LiteralPath $productsFile -Raw)).SelectNodes('//product') |
            ForEach-Object { $_.GetAttribute('intname') })
    } catch {
        return $true
    }
    return [bool]($names | Where-Object { $_ -notin @('updater', 'lightshot') })
}

function Get-UpdaterTasks {
    Get-ScheduledTask -ErrorAction SilentlyContinue | Where-Object {
        @($_.Actions | Where-Object {
            $_.Execute -and [Environment]::ExpandEnvironmentVariables($_.Execute.Trim('"')).StartsWith($updaterDir, [StringComparison]::OrdinalIgnoreCase)
        }).Count -gt 0
    }
}

function Remove-SkillbrainsUpdater {
    if (Test-OtherSkillbrainsProduct) {
        Write-Host "Another Skillbrains product is installed, so the Skillbrains Updater stays."
        return $true
    }

    # The "update-sys" task runs Updater.exe as SYSTEM.
    foreach ($task in @(Get-UpdaterTasks)) {
        Write-Host "Removing scheduled task '$($task.TaskPath)$($task.TaskName)'."
        Unregister-ScheduledTask -TaskName $task.TaskName -TaskPath $task.TaskPath -Confirm:$false -ErrorAction SilentlyContinue
    }

    $running = @(Get-Process -ErrorAction SilentlyContinue |
        Where-Object { $_.Path -and $_.Path.StartsWith($updaterDir, [StringComparison]::OrdinalIgnoreCase) })
    if ($running) {
        $running | Stop-Process -Force -ErrorAction SilentlyContinue
        $running | Wait-Process -Timeout 30 -ErrorAction SilentlyContinue
    }

    if (Test-Path -LiteralPath $updaterDir) {
        Write-Host "Removing $updaterDir"
        Remove-Item -LiteralPath $updaterDir -Recurse -Force -ErrorAction SilentlyContinue
    }
    Remove-Item -Path $updaterKey -Recurse -Force -ErrorAction SilentlyContinue

    # Drop the parent folder and key once nothing else from Skillbrains is in them.
    # Inno's uninstaller deletes itself shortly after it exits.
    $parentDir = Split-Path $updaterDir.TrimEnd('\') -Parent
    $waited = 0
    while ((Get-ChildItem -LiteralPath $parentDir -Recurse -File -Force -ErrorAction SilentlyContinue) -and ($waited -lt 20)) {
        Start-Sleep -Seconds 2
        $waited += 2
    }
    if ((Test-Path -LiteralPath $parentDir) -and -not (Get-ChildItem -LiteralPath $parentDir -Recurse -File -Force -ErrorAction SilentlyContinue)) {
        Remove-Item -LiteralPath $parentDir -Recurse -Force -ErrorAction SilentlyContinue
    }
    $parentKey = Split-Path $updaterKey -Parent
    if ((Test-Path $parentKey) -and -not (Get-ChildItem $parentKey -ErrorAction SilentlyContinue) -and
            -not (Get-Item $parentKey).Property) {
        Remove-Item -Path $parentKey -Force -ErrorAction SilentlyContinue
    }

    $ok = $true
    if (Get-UpdaterTasks) {
        Write-Host "Scheduled tasks that run the Skillbrains Updater are still registered."
        $ok = $false
    }
    if (Test-Path -LiteralPath $updaterDir) {
        Write-Host "$updaterDir is still present."
        $ok = $false
    }
    return $ok
}

$stopwatch = [Diagnostics.Stopwatch]::StartNew()
$exitCode = 0
try {
    if (-not (Get-AppEntry)) {
        Write-Host "Uninstall entry not found for '$displayNameLike'."
        # Earlier uninstalls left the Updater behind, so still remove it.
        if (-not (Remove-SkillbrainsUpdater)) { Exit 1 }
        Exit 0
    }

    # The uninstaller can't remove files a running copy holds.
    Get-Process -ErrorAction SilentlyContinue |
        Where-Object { $_.Path -and $_.Path -like "$installDir*" } |
        Stop-Process -Force -ErrorAction SilentlyContinue

    # Remove every registered copy, in case older releases sit side by side.
    # Each pass removes one entry or exits, so this loop ends.
    while ($entry = Get-AppEntry) {

        $command = $entry.UninstallString
        if ($command -match '(?i)msiexec') {
            $exe = "msiexec.exe"
            $argList = "/x $($entry.PSChildName) /qn /norestart"
        } else {
            $argList = ""
            if ($command -match '^\s*"([^"]+)"\s*(.*)$') {
                $exe = $Matches[1]; $argList = $Matches[2]
            } elseif ($command -match '(?i)^\s*(.+?\.exe)\s*(.*)$') {
                $exe = $Matches[1]; $argList = $Matches[2]
            } else {
                $exe = $command.Trim()
            }
            foreach ($a in ($uninstallArgs -split ' ')) {
                if ($a -and $argList -notmatch "(?i)(^|\s)$([regex]::Escape($a))(\s|$)") { $argList = "$argList $a" }
            }
            $argList = $argList.Trim()
        }

        Write-Host "Removing '$($entry.DisplayName)': $exe $argList"
        $process = Start-Process -FilePath $exe -ArgumentList $argList -PassThru -NoNewWindow
        $null = $process.Handle
        if (-not $process.WaitForExit((Get-RemainingMs))) {
            Write-Host "Uninstaller did not exit within ${removalTimeoutSeconds}s, stopping it."
            Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
            $null = $process.WaitForExit(10 * 1000)
            $exitCode = 1
        } else {
            Write-Host "Uninstall exit code: $($process.ExitCode)"
            if ($process.ExitCode -notin @(0, 3010, 1641)) { $exitCode = $process.ExitCode }
        }

        # The uninstaller can copy itself to a temp folder and return early, so
        # the entry disappearing is the real completion signal.
        while ((Test-Path $entry.PSPath) -and ((Get-RemainingMs) -gt 0)) {
            Start-Sleep -Seconds 5
        }
        if (Test-Path $entry.PSPath) {
            Write-Host "'$($entry.DisplayName)' is still registered after ${removalTimeoutSeconds}s."
            Exit 1
        }
    }

    if (Get-AppEntry) {
        Write-Host "Lightshot is still registered."
        Exit 1
    }

    if (-not (Remove-SkillbrainsUpdater)) { $exitCode = 1 }
} catch {
    Write-Host "Error: $_"
    Exit 1
}

Exit $exitCode
