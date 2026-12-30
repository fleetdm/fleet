# If the app is open, this script closes it, installs the update, then reopens the app
# for the same user. Unsaved changes are lost if the app doesn't close within 10 seconds.
$appPaths = @(__APP_PATHS__) | ForEach-Object { [Environment]::ExpandEnvironmentVariables($_) }
$appReopenArguments = __REOPEN_ARGUMENTS__

# Programs in users' sessions. Session 0 only runs services.
function Get-UserProcess {
    @(Get-Process -ErrorAction SilentlyContinue | Where-Object { $_.SessionId -ne 0 } | ForEach-Object {
        # Path is empty once the process exits, so read it only once.
        $path = $_.Path
        if ($path) { [pscustomobject]@{ Id = $_.Id; SessionId = $_.SessionId; Path = $path; StartTime = $_.StartTime } }
    })
}

# Other apps can use the same process name, so match the full path.
function Test-AppPath([string]$Path) {
    @($appPaths | Where-Object { $Path -like $_ }).Count -gt 0
}

# Programs in the app's folder, including helpers that show its windows or lock its files.
function Get-FolderProcess($Processes, $App) {
    $folder = "$(Split-Path $App.Path -Parent)\"
    @($Processes | Where-Object { $_.Path.StartsWith($folder, [StringComparison]::OrdinalIgnoreCase) })
}

function Test-AppOpen($App) {
    # The path of a Store-style (MSIX) app changes with each version.
    @(Get-UserProcess | Where-Object {
        $_.SessionId -eq $App.SessionId -and (Test-AppPath $_.Path) -and ($App.AppId -or $_.Path -eq $App.Path)
    }).Count -gt 0
}

# Fleet runs as SYSTEM, outside the user's session, so use a scheduled task to run a
# program as the user, by default without administrator rights.
function Start-ProgramAsUser([string]$UserName, [string]$FilePath, [string]$Arguments, [string]$RunLevel = 'Limited') {
    $action = @{ Execute = $FilePath }
    if ($Arguments) { $action.Argument = $Arguments }
    # By default, tasks run at a low priority and are stopped after 3 days.
    $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries `
        -Priority 5 -ExecutionTimeLimit ([TimeSpan]::Zero)
    $task = New-ScheduledTask -Action (New-ScheduledTaskAction @action) -Settings $settings `
        -Principal (New-ScheduledTaskPrincipal -UserId $UserName -LogonType Interactive -RunLevel $RunLevel)
    $name = "fleet-app-$([guid]::NewGuid())"
    Register-ScheduledTask -TaskName $name -InputObject $task -ErrorAction Stop | Out-Null
    try {
        Start-ScheduledTask -TaskName $name -ErrorAction Stop
        $notRunYet = 267011  # SCHED_S_TASK_HAS_NOT_RUN
        for ($i = 0; $i -lt 20 -and (Get-ScheduledTaskInfo -TaskName $name).LastTaskResult -eq $notRunYet; $i++) {
            Start-Sleep -Milliseconds 500
        }
        if ((Get-ScheduledTaskInfo -TaskName $name).LastTaskResult -eq $notRunYet) {
            throw "Windows didn't run the task for $UserName."
        }
    } finally {
        Unregister-ScheduledTask -TaskName $name -Confirm:$false -ErrorAction SilentlyContinue
    }
}

# Returns the user of a session. An app that was opened with another account, for example
# with "Run as administrator", can't be reopened with that account.
function Get-SessionUser($Process) {
    $filters = "Name = 'explorer.exe' AND SessionId = $($Process.SessionId)", "ProcessId = $($Process.Id)"
    foreach ($filter in $filters) {
        $owner = Get-CimInstance Win32_Process -Filter $filter -ErrorAction SilentlyContinue |
            Select-Object -First 1 | Invoke-CimMethod -MethodName GetOwner -ErrorAction SilentlyContinue
        if ($owner.User) { return "$($owner.Domain)\$($owner.User)" }
    }
}

# Returns what's needed to reopen the app, or nothing if that can't be determined.
function Get-AppInfo($Process) {
    $userName = Get-SessionUser $Process
    if (-not $userName) { return }
    $app = [pscustomobject]@{
        SessionId = $Process.SessionId
        UserName  = $userName
        Path      = $Process.Path
        AppId     = $null
    }
    # MSIX apps move to a new folder with each version, so they're reopened by ID.
    if ($app.Path -like '*\WindowsApps\*') {
        $package = Get-AppxPackage -AllUsers | Where-Object {
            $_.InstallLocation -and $app.Path.StartsWith("$($_.InstallLocation)\", [StringComparison]::OrdinalIgnoreCase)
        } | Select-Object -First 1
        if (-not $package) { return }
        [xml]$manifest = Get-Content -LiteralPath (Join-Path $package.InstallLocation 'AppxManifest.xml') -Raw
        $entry = @($manifest.Package.Applications.Application) |
            Where-Object { "\$($_.Executable)".Replace('/', '\') -like "*\$(Split-Path $app.Path -Leaf)" } | Select-Object -First 1
        if (-not $entry) { return }
        $app.AppId = "$($package.PackageFamilyName)!$($entry.Id)"
    }
    $app
}

function Stop-Update([string]$Reason, $Apps) {
    Write-Host "Error: $Reason The update wasn't installed."
    Open-ClosedApp $Apps
    Exit 1
}

# Closes the app and returns what's needed to reopen it: one entry for each user and copy
# of the app.
function Close-OpenApp {
    $apps = @()
    $askTimer = [Diagnostics.Stopwatch]::StartNew()
    $forceTimer = $null
    while ($true) {
        $processes = Get-UserProcess
        $open = @($processes | Where-Object { Test-AppPath $_.Path })

        # Check every time, because a user can open the app while it's being closed.
        foreach ($group in ($open | Group-Object SessionId, Path)) {
            $main = $group.Group | Sort-Object StartTime | Select-Object -First 1
            if ($apps | Where-Object { $_.SessionId -eq $main.SessionId -and $_.Path -eq $main.Path }) { continue }
            $app = Get-AppInfo $main
            if (-not $app) {
                if (-not (Get-Process -Id $main.Id -ErrorAction SilentlyContinue)) { continue }
                Stop-Update "Couldn't find how to reopen $($main.Path), so it was left open." $apps
            }
            $apps += $app
            Write-Host "Closing $($app.Path) for $($app.UserName)."
            # Without /F, taskkill asks the app to close. It needs administrator rights if the
            # app has them. conhost hides its window.
            $ids = (Get-FolderProcess $processes $app | Where-Object { $_.SessionId -eq $app.SessionId } |
                ForEach-Object { "/PID $($_.Id)" }) -join ' '
            try { Start-ProgramAsUser $app.UserName 'conhost.exe' "--headless taskkill.exe $ids" 'Highest' }
            catch { Write-Host "Couldn't ask the app to close: $_" }
            $askTimer.Restart()
        }

        if ($open.Count -eq 0 -or $askTimer.Elapsed.TotalSeconds -ge 10) {
            # Helpers can outlive the app's window.
            $left = @($apps | ForEach-Object { Get-FolderProcess $processes $_ })
            if ($left.Count -eq 0) { break }
            if (-not $forceTimer) {
                if ($open.Count -gt 0) { Write-Host "The app is still open after 10 seconds. Forcing it to close." }
                $forceTimer = [Diagnostics.Stopwatch]::StartNew()
            } elseif ($forceTimer.Elapsed.TotalSeconds -gt 30) {
                Stop-Update "The app couldn't be closed." $apps
            }
            Stop-Process -Id ($left.Id | Select-Object -Unique) -Force -ErrorAction SilentlyContinue
        }
        Start-Sleep -Milliseconds 500
    }
    $apps
}

# Failing to reopen the app doesn't change the exit code. If it did, Fleet would report a
# finished update as failed and install it again.
function Open-ClosedApp($Apps) {
    foreach ($app in $Apps) {
        try {
            if (-not $app.AppId -and -not (Test-Path -LiteralPath $app.Path)) {
                # The update can move the app, for example from Program Files (x86).
                $newPath = $appPaths | Where-Object { Test-Path -LiteralPath $_ } | Select-Object -First 1
                if (-not $newPath) { throw "$($app.Path) no longer exists." }
                $app.Path = $newPath
            }
            if (Test-AppOpen $app) { continue }
            if ($app.AppId) {
                Start-ProgramAsUser $app.UserName 'explorer.exe' "shell:AppsFolder\$($app.AppId)"
            } else {
                Start-ProgramAsUser $app.UserName $app.Path $appReopenArguments
            }
            for ($i = 0; $i -lt 30 -and -not (Test-AppOpen $app); $i++) { Start-Sleep -Milliseconds 500 }
            if (-not (Test-AppOpen $app)) { throw "it didn't start within 15 seconds." }
            Write-Host "Reopened the app for $($app.UserName)."
        } catch {
            Write-Host "Couldn't reopen the app: $_"
        }
    }
}

$closedApps = @(Close-OpenApp)
try {

__INSTALL_SCRIPT__

} finally {
    # Also runs when the install fails, so that the user isn't left without the app.
    Open-ClosedApp $closedApps
}
