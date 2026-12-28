# If the app is open, this script closes it, installs the update, then reopens the app
# for the same user. Unsaved changes are lost if the app doesn't close within 10 seconds.
$appPaths = @(__APP_PATHS__) | ForEach-Object { [Environment]::ExpandEnvironmentVariables($_) }
$appReopenArguments = __REOPEN_ARGUMENTS__

# Programs in users' sessions. Session 0 only runs services.
function Get-UserProcess {
    @(Get-Process -ErrorAction SilentlyContinue | Where-Object { $_.SessionId -ne 0 -and $_.Path })
}

# Other apps can use the same process name, so match the full path.
function Test-AppPath([string]$Path) {
    @($appPaths | Where-Object { $Path -like $_ }).Count -gt 0
}

function Test-AppOpen($App) {
    # The path of a Store-style (MSIX) app changes with each version.
    @(Get-UserProcess | Where-Object {
        $_.SessionId -eq $App.SessionId -and (Test-AppPath $_.Path) -and ($App.AppId -or $_.Path -eq $App.Path)
    }).Count -gt 0
}

# Fleet runs as SYSTEM, outside the user's session, so use a scheduled task to run a
# program as the user, without administrator rights.
function Start-ProgramAsUser([string]$UserName, [string]$FilePath, [string]$Arguments) {
    $action = @{ Execute = $FilePath }
    if ($Arguments) { $action.Argument = $Arguments }
    # By default, tasks run at a low priority and are stopped after 3 days.
    $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries `
        -Priority 5 -ExecutionTimeLimit ([TimeSpan]::Zero)
    $task = New-ScheduledTask -Action (New-ScheduledTaskAction @action) -Settings $settings `
        -Principal (New-ScheduledTaskPrincipal -UserId $UserName -LogonType Interactive -RunLevel Limited)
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

# Returns what's needed to reopen the app, or nothing if that can't be determined.
function Get-AppInfo($Process) {
    $owner = Get-CimInstance Win32_Process -Filter "ProcessId = $($Process.Id)" -ErrorAction SilentlyContinue |
        Invoke-CimMethod -MethodName GetOwner -ErrorAction SilentlyContinue
    if (-not $owner.User) { return }
    $app = [pscustomobject]@{
        SessionId = $Process.SessionId
        UserName  = "$($owner.Domain)\$($owner.User)"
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
            Where-Object { "\$($_.Executable)" -like "*\$(Split-Path $app.Path -Leaf)" } | Select-Object -First 1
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
    $forced = $false
    $timer = [Diagnostics.Stopwatch]::StartNew()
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
            # Without /F, taskkill asks the app to close. conhost hides its window.
            $ids = ($group.Group | ForEach-Object { "/PID $($_.Id)" }) -join ' '
            try { Start-ProgramAsUser $app.UserName 'conhost.exe' "--headless taskkill.exe $ids" }
            catch { Write-Host "Couldn't ask the app to close: $_" }
        }

        if ($open.Count -eq 0 -or $timer.Elapsed.TotalSeconds -ge 10) {
            # Helper programs in the app's folder can outlive its window and lock its files.
            $folders = @($apps | ForEach-Object { "$(Split-Path $_.Path -Parent)\" } | Select-Object -Unique)
            $left = @($processes | Where-Object {
                $path = $_.Path
                @($folders | Where-Object { $path.StartsWith($_, [StringComparison]::OrdinalIgnoreCase) }).Count -gt 0
            })
            if ($left.Count -eq 0) { break }
            if ($timer.Elapsed.TotalSeconds -gt 40) { Stop-Update "The app couldn't be closed." $apps }
            if ($open.Count -gt 0 -and -not $forced) {
                Write-Host "The app is still open after 10 seconds. Forcing it to close."
                $forced = $true
            }
            $left | Stop-Process -Force -ErrorAction SilentlyContinue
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
