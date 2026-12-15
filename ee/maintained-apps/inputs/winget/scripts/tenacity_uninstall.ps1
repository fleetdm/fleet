# Runs Tenacity's Inno Setup uninstaller silently.

$displayNameLike = "Tenacity *"
$publisher = "Tenacity Team"
$installDirs = @("$env:ProgramFiles\Tenacity\", "${env:ProgramFiles(x86)}\Tenacity\")
$uninstallArgs = '/VERYSILENT /SUPPRESSMSGBOXES /NORESTART'
# Shared by every wait below, and under Fleet's 5-minute script timeout so a hung
# uninstaller is still stopped and reported.
$removalTimeoutSeconds = 240

$uninstallKeys = @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*',
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'
)

function Stop-RunningApp {
    $dirs = @($installDirs) + @(Get-ItemProperty -Path $uninstallKeys -ErrorAction SilentlyContinue |
        Where-Object { $_.DisplayName -like $displayNameLike -and $_.InstallLocation } |
        ForEach-Object { $_.InstallLocation.TrimEnd('\') + '\' })
    $running = @(Get-Process -ErrorAction SilentlyContinue | Where-Object {
        $proc = $_
        $proc.Path -and ($dirs | Where-Object { $proc.Path.StartsWith($_, [StringComparison]::OrdinalIgnoreCase) })
    })
    if ($running) {
        Write-Host "Stopping running Tenacity processes: $(($running | ForEach-Object { $_.Name }) -join ', ')"
        $running | Stop-Process -Force -ErrorAction SilentlyContinue
        $running | Wait-Process -Timeout 30 -ErrorAction SilentlyContinue
    }
}

function Get-AppEntry {
    Get-ItemProperty -Path $uninstallKeys -ErrorAction SilentlyContinue |
        Where-Object { $_.DisplayName -like $displayNameLike -and $_.Publisher -like "$publisher*" -and $_.UninstallString } |
        Sort-Object { $_.UninstallString -notmatch '(?i)msiexec' } |
        Select-Object -First 1
}

function Get-RemainingMs {
    [int][Math]::Max(0, ($removalTimeoutSeconds - $stopwatch.Elapsed.TotalSeconds) * 1000)
}

$stopwatch = [Diagnostics.Stopwatch]::StartNew()
$exitCode = 0
try {
    if (-not (Get-AppEntry)) {
        Write-Host "Uninstall entry not found for '$displayNameLike'."
        Exit 0
    }

    # The uninstaller can't remove files a running copy holds.
    Stop-RunningApp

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
            # An install that failed while Tenacity was open can leave the entry
            # without its uninstaller. Reinstalling restores it.
            if (-not (Test-Path -LiteralPath $exe)) {
                Write-Host "Uninstaller for '$($entry.DisplayName)' not found at $exe. Reinstall Tenacity, then uninstall it again."
                Exit 1
            }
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
        Write-Host "Tenacity is still registered."
        Exit 1
    }
} catch {
    Write-Host "Error: $_"
    Exit 1
}

Exit $exitCode
