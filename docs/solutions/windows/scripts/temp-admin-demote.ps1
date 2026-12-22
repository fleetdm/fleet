# Removes local admin for every expired temporary admin grant, then deletes the grant and
# its removal task. Runs as the "Windows - Temporary admin removed on time" policy's
# automation, for grants the removal task missed.
# Exit 1 keeps the grant, so the policy keeps failing and this script runs again.

# Stop on any error, so a failed membership lookup never leads to a grant being deleted.
$ErrorActionPreference = 'Stop'
$GrantsKey = 'HKLM:\SOFTWARE\TempAdmin\Grants'
if (-not (Test-Path $GrantsKey)) { Write-Output 'No temporary admin grants.'; exit 0 }

# ADSI, not Get-LocalGroupMember: that cmdlet fails if it can't resolve one of the members.
$adminsName = ([Security.Principal.SecurityIdentifier]'S-1-5-32-544').Translate([Security.Principal.NTAccount]).Value.Split('\')[-1]
$admins = [ADSI]"WinNT://./$adminsName,group"
$memberSids = @($admins.Invoke('Members') | ForEach-Object {
    (New-Object Security.Principal.SecurityIdentifier($_.GetType().InvokeMember('objectSid', 'GetProperty', $null, $_, $null), 0)).Value
})

$now = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
$failed = $false
foreach ($sid in (Get-Item $GrantsKey).Property) {
    $expires = 0L
    [void][long]::TryParse([string](Get-ItemPropertyValue $GrantsKey $sid), [ref]$expires)
    if ($expires -gt $now) { continue }
    if ($sid -notmatch '^S-1-[0-9-]+$') { Write-Output "Skipping invalid grant name '$sid'."; $failed = $true; continue }
    if ($memberSids -contains $sid) {
        try { $admins.Remove("WinNT://$sid"); Write-Output "Removed $sid from Administrators." }
        catch { Write-Output "Failed to remove ${sid}: $($_.Exception.InnerException.Message)"; $failed = $true; continue }
    }
    Remove-ItemProperty $GrantsKey $sid
    Unregister-ScheduledTask -TaskName "TempAdmin $sid" -Confirm:$false -ErrorAction SilentlyContinue
}
if ($failed) { exit 1 }
