# Runs Aegisub's Inno Setup uninstaller silently.

$displayNameLike = "Aegisub *"
$publisher = "Aegisub Team"
$installDir = "${env:ProgramFiles}\Aegisub\"
$uninstallArgs = '/VERYSILENT /SUPPRESSMSGBOXES /NORESTART'
# Shared by every wait below, and under Fleet's 5-minute script timeout so a hung
# uninstaller is still stopped and reported.
$removalTimeoutSeconds = 240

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

# The uninstaller leaves the setup's config file behind. Remove only that, and the folder once it's empty.
function Remove-Leftover {
    $leftover = Join-Path $installDir 'installer_config.json'
    Remove-Item -LiteralPath $leftover -Force -ErrorAction SilentlyContinue
    if (Test-Path -LiteralPath $leftover) {
        Write-Host "Couldn't remove $leftover."
        Exit 1
    }
    # The uninstaller can still be deleting its own files after its entry is gone.
    for ($i = 0; $i -lt 15 -and (Get-ChildItem -LiteralPath $installDir -Force -ErrorAction SilentlyContinue); $i++) {
        Start-Sleep -Seconds 1
    }
    if ((Test-Path -LiteralPath $installDir) -and -not (Get-ChildItem -LiteralPath $installDir -Force)) {
        Remove-Item -LiteralPath $installDir -Force -ErrorAction SilentlyContinue
    }
}

function Get-RemainingMs {
    [int][Math]::Max(0, ($removalTimeoutSeconds - $stopwatch.Elapsed.TotalSeconds) * 1000)
}

$stopwatch = [Diagnostics.Stopwatch]::StartNew()
$exitCode = 0
try {
    if (-not (Get-AppEntry)) {
        Write-Host "Uninstall entry not found for '$displayNameLike'."
        Remove-Leftover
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
        Write-Host "Aegisub is still registered."
        Exit 1
    }
    Remove-Leftover
} catch {
    Write-Host "Error: $_"
    Exit 1
}

Exit $exitCode
