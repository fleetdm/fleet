# If the app is open, this script closes it, installs the update, then reopens the app
# for the same user. Unsaved changes are lost if the app doesn't close within 10 seconds.
$appPaths = @(__APP_PATHS__) | ForEach-Object { [Environment]::ExpandEnvironmentVariables($_) }
$appReopenArguments = __REOPEN_ARGUMENTS__

function Get-OpenApp {
    # Other apps can use the same process name, so match the full path. Session 0 only
    # runs services.
    @(Get-Process -ErrorAction SilentlyContinue | Where-Object {
        $process = $_
        $process.SessionId -ne 0 -and $process.Path -and ($appPaths | Where-Object { $process.Path -like $_ })
    })
}

function Test-AppOpen([int]$SessionId) {
    @(Get-OpenApp | Where-Object { $_.SessionId -eq $SessionId }).Count -gt 0
}

function Get-AppFolderProcess([string[]]$Folders) {
    @(Get-Process -ErrorAction SilentlyContinue | Where-Object {
        $process = $_
        $process.SessionId -ne 0 -and $process.Path -and
            ($Folders | Where-Object { $process.Path.StartsWith("$_\", [StringComparison]::OrdinalIgnoreCase) })
    })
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

# Closes the app and returns what's needed to reopen it, one entry for each user.
function Close-OpenApp {
    $apps = @(foreach ($session in (Get-OpenApp | Group-Object SessionId)) {
        $main = $session.Group | Sort-Object StartTime | Select-Object -First 1
        $owner = Get-CimInstance Win32_Process -Filter "ProcessId = $($main.Id)" -ErrorAction SilentlyContinue |
            Invoke-CimMethod -MethodName GetOwner -ErrorAction SilentlyContinue
        $userName = $null
        if ($owner.User) { $userName = "$($owner.Domain)\$($owner.User)" }
        $app = [pscustomobject]@{
            SessionId = [int]$session.Name
            UserName  = $userName
            Path      = $main.Path
            Ids       = $session.Group.Id
            AppId     = $null
        }
        # Store-style (MSIX) apps move to a new folder with each version, so they're
        # reopened by ID.
        if ($app.Path -like '*\WindowsApps\*') {
            $package = Get-AppxPackage -AllUsers | Where-Object {
                $_.InstallLocation -and $app.Path.StartsWith("$($_.InstallLocation)\", [StringComparison]::OrdinalIgnoreCase)
            } | Select-Object -First 1
            if ($package) {
                [xml]$manifest = Get-Content -LiteralPath (Join-Path $package.InstallLocation 'AppxManifest.xml') -Raw
                $entry = @($manifest.Package.Applications.Application) |
                    Where-Object { "\$($_.Executable)" -like "*\$(Split-Path $app.Path -Leaf)" } | Select-Object -First 1
                if ($entry) { $app.AppId = "$($package.PackageFamilyName)!$($entry.Id)" }
            }
        }
        $app
    })
    if ($apps.Count -eq 0) { return }

    foreach ($app in $apps) {
        Write-Host "Closing $($app.Path) for $($app.UserName)."
        if (-not $app.UserName) { continue }
        # Without /F, taskkill asks the app to close. conhost hides its window.
        try { Start-ProgramAsUser $app.UserName 'conhost.exe' "--headless taskkill.exe $(($app.Ids | ForEach-Object { "/PID $_" }) -join ' ')" }
        catch { Write-Host "Couldn't ask the app to close: $_" }
    }
    $timer = [Diagnostics.Stopwatch]::StartNew()
    while ((Get-OpenApp).Count -gt 0 -and $timer.Elapsed.TotalSeconds -lt 10) { Start-Sleep -Milliseconds 500 }

    if ((Get-OpenApp).Count -gt 0) { Write-Host "The app is still open after 10 seconds. Forcing it to close." }
    # Helper programs in the app's folder can outlive its window and lock its files.
    $folders = @($apps | ForEach-Object { Split-Path $_.Path -Parent } | Select-Object -Unique)
    $timer.Restart()
    while ($true) {
        $left = @(Get-OpenApp) + @(Get-AppFolderProcess $folders)
        if ($left.Count -eq 0) { break }
        if ($timer.Elapsed.TotalSeconds -gt 30) {
            Write-Host "Error: The app couldn't be closed, so the update wasn't installed."
            Open-ClosedApp $apps
            Exit 1
        }
        $left | Stop-Process -Force -ErrorAction SilentlyContinue
        Start-Sleep -Milliseconds 500
    }
    $apps
}

function Open-ClosedApp($Apps) {
    foreach ($app in $Apps) {
        try {
            if (Test-AppOpen $app.SessionId) { continue }
            if (-not $app.UserName) { throw "its user is unknown." }
            if ($app.AppId) {
                Start-ProgramAsUser $app.UserName 'explorer.exe' "shell:AppsFolder\$($app.AppId)"
            } elseif (Test-Path -LiteralPath $app.Path) {
                Start-ProgramAsUser $app.UserName $app.Path $appReopenArguments
            } else {
                throw "$($app.Path) no longer exists."
            }
            for ($i = 0; $i -lt 30 -and -not (Test-AppOpen $app.SessionId); $i++) { Start-Sleep -Milliseconds 500 }
            if (-not (Test-AppOpen $app.SessionId)) { throw "it didn't start within 15 seconds." }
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
