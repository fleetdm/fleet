# Runs Meld's NSIS uninstaller silently.

$displayNameLike = "Meld"
$publisher = "Meld Project"
$installDir = "${env:ProgramFiles}\Meld\"
$uninstallArgs = '/S /AllUsers'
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
    Get-Process -ErrorAction SilentlyContinue |
        Where-Object { $_.Path -and $_.Path -like "$installDir*" } |
        Stop-Process -Force -ErrorAction SilentlyContinue

    # Remove every registered copy, in case older releases sit side by side.
    # Each pass removes one entry or exits, so this loop ends.
    while ($entry = Get-AppEntry) {

        $command = $entry.UninstallString
        $uninstaller = $null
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
            $uninstaller = $exe

            # Updating from 3.24.0 can leave its entry behind in the 32-bit registry
            # view, pointing to an uninstaller that is already gone.
            if (-not (Test-Path -LiteralPath $uninstaller)) {
                # An uninstaller that just ran can still be deleting files.
                $appExe = Join-Path (Split-Path $uninstaller) 'meld.exe'
                for ($i = 0; $i -lt 6 -and (Test-Path -LiteralPath $appExe); $i++) { Start-Sleep -Seconds 5 }
                if (Test-Path -LiteralPath $appExe) {
                    Write-Host "Meld is still installed, but its uninstaller is missing: $uninstaller"
                    Exit 1
                }

                Write-Host "Removing the leftover entry for version $($entry.DisplayVersion)."
                Remove-Item -Path $entry.PSPath -Recurse -Force -ErrorAction Stop
                continue
            }
        }

        Write-Host "Removing '$($entry.DisplayName)': $exe $argList"
        $process = Start-Process -FilePath $exe -ArgumentList $argList -PassThru -NoNewWindow
        $null = $process.Handle
        if (-not $process.WaitForExit((Get-RemainingMs))) {
            Write-Host "Uninstaller did not exit within ${removalTimeoutSeconds}s, stopping it."
            Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
        }
        if ($process.HasExited) {
            Write-Host "Uninstall exit code: $($process.ExitCode)"
            if ($process.ExitCode -notin @(0, 3010, 1641)) { $exitCode = $process.ExitCode }
        }

        # The uninstaller can copy itself to a temp folder and return early, so
        # the entry disappearing is the real completion signal.
        # A leftover entry stays, but its uninstaller doesn't.
        while ((Test-Path $entry.PSPath) -and ((Get-RemainingMs) -gt 0)) {
            Start-Sleep -Seconds 5
            if ($uninstaller -and -not (Test-Path -LiteralPath $uninstaller)) { break }
        }
        if ((Test-Path $entry.PSPath) -and (-not $uninstaller -or (Test-Path -LiteralPath $uninstaller))) {
            Write-Host "'$($entry.DisplayName)' is still registered after ${removalTimeoutSeconds}s."
            Exit 1
        }
    }

    if (Get-AppEntry) {
        Write-Host "Meld is still registered."
        Exit 1
    }
} catch {
    Write-Host "Error: $_"
    Exit 1
}

Exit $exitCode
