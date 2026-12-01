# rollback-kb5132057.ps1
# Rolls a Windows host back to the cumulative update it had before the 2026-11 Preview Update
# (KB5132057, OS revision .10075), for example 26300.10075 -> 26300.9974 (KB5132061).
#   1. Finds the KB's cumulative update package (Package_for_RollupFix ... .10075.x) and stops
#      unless an earlier cumulative update is still in the component store to fall back to.
#   2. Removes the package with DISM (Remove-WindowsPackage). wusa.exe /uninstall isn't used
#      because it can't remove a cumulative update that ships combined with a servicing stack update.
#   3. Turns off "Get the latest updates as soon as they're available"
#      (IsContinuousInnovationOptedIn), the setting that lets Windows Update install optional
#      preview updates on its own. Without this the KB is likely to come straight back.
#   4. Leaves a marker file so a later run doesn't remove the KB a second time if Windows Update
#      or a user reinstalls it. Delete the marker to allow another rollback.
# Never restarts the host: the rollback finishes on the next restart.
# Built for Fleet "Run script" (runs as SYSTEM). Safe to run more than once.
# Undo: install KB5132057 again from Settings > Windows Update and turn the toggle back on.
# Exit: 0 = removal staged, already staged, or nothing to do. 1 = error or needs a look.

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$Kb = 'KB5132057'
$Revision = 10075
$Marker = Join-Path $env:ProgramData 'Fleet\kb5132057-rolled-back.txt'
$UxKey = 'HKLM:\SOFTWARE\Microsoft\WindowsUpdate\UX\Settings'

# Package_for_RollupFix~31bf3856ad364e35~amd64~~26100.10075.1.25 -> 10075
# The package carries the 26100 base build even on hosts that report 26200 or 26300, so match on revision.
function Get-LcuRevision([string]$PackageName) {
    $parts = ($PackageName -split '~')[-1] -split '\.'
    if ($parts.Count -ge 2 -and $parts[1] -match '^\d+$') { return [int]$parts[1] }
    return -1
}

try {
    $lcus = @(Get-WindowsPackage -Online | Where-Object { $_.PackageName -like 'Package_for_RollupFix~*' })
    $target = @($lcus | Where-Object { (Get-LcuRevision $_.PackageName) -eq $Revision })

    if ($target.Count -eq 0) {
        Write-Output "$Kb (revision .$Revision) isn't in the component store. Nothing to do."
        exit 0
    }
    if ($target.Count -gt 1) {
        Write-Output "ERROR: found $($target.Count) packages for revision .$Revision, not removing anything: $(($target | ForEach-Object { $_.PackageName }) -join ', ')"
        exit 1
    }

    $name = $target[0].PackageName
    $state = "$($target[0].PackageState)"
    Write-Output "Found $name (state: $state)."

    if ($state -eq 'UninstallPending') {
        Write-Output "Removal of $Kb is already staged. Restart this host to finish the rollback."
        exit 0
    }
    if ($state -ne 'Installed') {
        Write-Output "$Kb isn't the active cumulative update (state: $state). Nothing removed."
        if ($state -in @('InstallPending', 'PartiallyInstalled')) { exit 1 }
        exit 0
    }

    if (Test-Path -LiteralPath $Marker) {
        Write-Output "ERROR: this host was already rolled back ($(Get-Content -LiteralPath $Marker -TotalCount 1)) and $Kb is installed again, so Windows Update or a user reinstalled it."
        Write-Output "Not removing it a second time. Find out why it came back, then delete $Marker to allow another rollback."
        exit 1
    }

    # The update Windows falls back to is the newest superseded cumulative update still in the store.
    $previous = @($lcus | Where-Object { "$($_.PackageState)" -eq 'Superseded' } |
        ForEach-Object { Get-LcuRevision $_.PackageName } |
        Where-Object { $_ -ge 0 -and $_ -lt $Revision } | Sort-Object -Descending)
    if ($previous.Count -eq 0) {
        Write-Output "ERROR: no earlier cumulative update is left in the component store to fall back to. Leaving $Kb installed."
        exit 1
    }
    Write-Output "Rolling back to cumulative update revision .$($previous[0])."

    $result = Remove-WindowsPackage -Online -PackageName $name -NoRestart
    Write-Output "Removed $name. Restart needed: $($result.RestartNeeded)."

    New-Item -ItemType Directory -Path (Split-Path -Parent $Marker) -Force | Out-Null
    Set-Content -LiteralPath $Marker -Value ("{0:u} removed {1}, fell back to revision .{2}" -f (Get-Date).ToUniversalTime(), $name, $previous[0])

    $optIn = (Get-ItemProperty -LiteralPath $UxKey -Name IsContinuousInnovationOptedIn -ErrorAction SilentlyContinue).IsContinuousInnovationOptedIn
    if ($optIn -eq 1) {
        Set-ItemProperty -LiteralPath $UxKey -Name IsContinuousInnovationOptedIn -Value 0 -Type DWord
        Write-Output "Turned off 'Get the latest updates as soon as they're available' (was on) so Windows Update doesn't reinstall the preview update on its own."
    } else {
        Write-Output "'Get the latest updates as soon as they're available' is already off."
    }

    Write-Output "DONE: restart this host to finish the rollback of $Kb."
    exit 0
} catch {
    Write-Output "ERROR: $_"
    exit 1
}
